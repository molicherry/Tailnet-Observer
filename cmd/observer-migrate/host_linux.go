//go:build linux && amd64

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/linuxpaths"
	"golang.org/x/sys/unix"
)

type linuxHost struct {
	services
	journal
	preserve bool
}

var (
	errHost      = errors.New("run the installed kit as local root on a systemd host, with a private migration directory")
	errBusy      = errors.New("another migration operation holds the local lock")
	errResources = errors.New("a daemon, socket or tailscale0 interface still owns VPN resources")
	errFresh     = errors.New("an empty, dedicated, private Full state directory is required")
)

func runLocal(ctx context.Context, cmd command, w io.Writer) (err error) {
	if os.Getuid() != 0 || os.Geteuid() != 0 || unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}) != nil ||
		safeDir("/run/systemd/system", false) != nil {
		return errHost
	}
	m := linuxHost{services: services{run: systemctl}, journal: journal{dir: migrationDir}, preserve: cmd.preserve}
	if strings.HasPrefix(cmd.action, "update-") {
		unix.Umask(0077)
		return runUpdate(ctx, m, cmd, w)
	}
	if cmd.action == "check-original" {
		old, err := m.checkOriginal(ctx)
		if err != nil {
			return err
		}
		mode := "a separate login"
		if cmd.preserve {
			mode = "same-device verification"
		}
		_, err = fmt.Fprintf(w, "Original client eligible for %s. Version=%s  enabled=%t  DNS=%t  routes=%t  SSH=%t  shields=%t  MagicDNS=%t\nNo changes. Stage the verified kit and run plan before switching.\n", mode, old.Version, old.Enabled, old.Identity.Policy.DNS, old.Identity.Policy.Routes, old.Identity.Policy.SSH, old.Identity.Policy.Shields, old.Identity.Policy.MagicDNS)
		return err
	}
	self, err := os.Executable()
	if err != nil || self != kitDir+"/bin/observer-migrate" {
		return errHost
	}
	unix.Umask(0077)
	if cmd.action == "guard-start" {
		if err := upgradeBoot(ctx, m); err != nil {
			return err
		}
		return m.guardStart(ctx)
	}
	lock, err := m.lock()
	if cmd.action == "watch" && errors.Is(err, errBusy) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, closeFile(lock)) }()
	if cmd.action != "status" && cmd.action != "watch" {
		r, e := readUpdate()
		if e != nil || r.ID != "" && !r.Finished() {
			return errBusy
		}
	}
	t, err := m.load()
	if err != nil {
		return err
	}
	if cmd.action != "plan" && cmd.action != "begin" {
		m.preserve = t.preserves()
	}
	err = execute(ctx, m, &t, cmd)
	return report(w, cmd, t, err)
}

func (linuxHost) now() (stamp, error) {
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	var since unix.Timespec
	if err != nil || len(bytes.TrimSpace(boot)) != 36 || unix.ClockGettime(unix.CLOCK_BOOTTIME, &since) != nil {
		return stamp{}, errExpired
	}
	return stamp{Boot: hash(boot), Uptime: time.Duration(since.Nano()), UTC: time.Now().Unix()}, nil
}

type limitedOutput struct{ buf bytes.Buffer }

func (w *limitedOutput) Write(b []byte) (int, error) {
	if len(b)+w.buf.Len() > 64<<10 {
		return 0, errManager
	}
	return w.buf.Write(b)
}

func localCommand(parent context.Context, timeout time.Duration, path string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C", "SYSTEMD_COLORS=0", "SYSTEMD_PAGER=cat"}
	cmd.WaitDelay = time.Second
	var output limitedOutput
	cmd.Stdout = &output
	err := cmd.Run()
	return output.buf.Bytes(), err
}

func systemctl(ctx context.Context, args ...string) ([]byte, error) {
	timeout := 5 * time.Second
	if args[0] == "stop" || args[0] == "start" {
		timeout = 55 * time.Second
	}
	return localCommand(ctx, timeout, linuxpaths.Systemctl(), append([]string{"--system", "--no-ask-password", "--no-pager"}, args...)...)
}

func onlyDaemon(ctx context.Context, expected int) bool {
	out, err := localCommand(ctx, 3*time.Second, linuxpaths.Pgrep(), "-x", "tailscaled")
	if expected > 1 {
		return err == nil && strings.TrimSpace(string(out)) == strconv.Itoa(expected)
	}
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 1 && len(out) == 0 && ctx.Err() == nil
}

func missing(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
}

func released(ctx context.Context) error {
	if !onlyDaemon(ctx, 0) || !missing(socketPath) || !missing("/sys/class/net/tailscale0") ||
		(!missing("/run/tailscale") && safeDir("/run/tailscale", false) != nil) {
		return errResources
	}
	return nil
}

func freshDir() error {
	if safeDir(newDir, true) != nil {
		return errFresh
	}
	f, err := os.Open(newDir)
	if err != nil {
		return errFresh
	}
	_, err = f.Readdirnames(1)
	if closeFile(f) != nil || err != io.EOF {
		return errFresh
	}
	return nil
}

func (m linuxHost) preflight(ctx context.Context) (baseline, error) {
	if persistentDir(m.dir) != nil || persistentDir(newDir) != nil {
		return baseline{}, errPersistent
	}
	if err := checkKit(ctx); err != nil {
		return baseline{}, err
	}
	if err := m.watchReady(ctx); err != nil {
		return baseline{}, err
	}
	if err := freshDir(); err != nil {
		return baseline{}, err
	}
	next, err := m.query(ctx, core)
	if err != nil || next.load != "loaded" || next.enabled != "disabled" || !next.stopped() {
		return baseline{}, errConflict
	}
	return m.checkOriginal(ctx)
}

func (m linuxHost) checkOriginal(ctx context.Context) (baseline, error) {
	if err := persistentDir(oldDir); err != nil {
		return baseline{}, err
	}
	if err := m.noConflict(ctx); err != nil {
		return baseline{}, err
	}
	if info, err := os.Stat("/dev/net/tun"); err != nil || info.Mode()&fs.ModeCharDevice == 0 ||
		!missing(unitsDir+original) || !missing("/run/systemd/system/"+original) {
		return baseline{}, errHost
	}
	old, err := m.originalReady(ctx)
	if err != nil || !onlyDaemon(ctx, old.pid) {
		return baseline{}, errConflict
	}
	// On merged-/usr hosts systemd may report the legacy /lib spelling.
	// The packaging check must cover exactly the fragment actually loaded.
	loaded, e1 := os.Stat(old.path)
	pinned, e2 := os.Stat(vendorUnit)
	if e1 != nil || e2 != nil || !os.SameFile(loaded, pinned) {
		return baseline{}, errCustom
	}
	b, err := originalFiles(ctx)
	if err != nil {
		return baseline{}, err
	}
	defer b.clear()
	id, version, err := observe(ctx, old, false, b.port, m.preserve)
	if err != nil {
		return baseline{}, err
	}
	base := baseline{Identity: id, Version: version, Enabled: old.enabled == "enabled", Installation: b.installation, Invocation: old.invocation}
	if m.preserve {
		base.Daemon, err = fileHash(ctx, oldBinary, true)
		if err != nil || !currentLinuxRelease(base.Version) || !base.canPreserveLinux() {
			return baseline{}, errPreserve
		}
	}
	return base, nil
}

func (m linuxHost) stopOriginal(ctx context.Context, t transaction) error {
	if err := m.services.duringTrial(m, t).stopOriginal(ctx, t); err != nil {
		return err
	}
	// Do not label a snapshot as quiescent while a daemon, interface or
	// socket has survived the service stop.
	return released(ctx)
}

func (m linuxHost) startFull(ctx context.Context, t transaction) (string, error) {
	if err := m.watchReady(ctx); err != nil {
		return "", err
	}
	if err := m.noConflict(ctx); err != nil {
		return "", err
	}
	if err := released(ctx); err != nil {
		return "", err
	}
	if !missing("/run/tailscale") {
		return "", errResources
	}
	if err := freshDir(); err != nil {
		return "", err
	}
	if err := checkKit(ctx); err != nil {
		return "", err
	}
	if t.preserves() {
		if err := m.stageSameDevice(ctx, t); err != nil {
			return "", err
		}
	}
	inv, err := m.services.duringTrial(m, t).startFull(ctx, t)
	if err != nil {
		return "", err
	}
	// Type=exec only proves execve succeeded. Establish that the socket is
	// actually served by this invocation before prompting the operator.
	ready, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for {
		u, err := m.query(ready, core)
		if err != nil || !u.running() || u.invocation != inv {
			return "", errManager
		}
		if !missing(socketPath) {
			var id identity
			id, _, err = observe(ready, u, true, "", t.preserves())
			if errors.Is(err, errPending) {
				if !t.preserves() {
					return inv, nil
				}
			}
			if err == nil {
				if t.preserves() && id == t.Original.Identity {
					return inv, nil
				}
				return "", errIdentity // unattended login in a fresh directory
			}
		}
		select {
		case <-ready.Done():
			return "", errManager
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func (m linuxHost) inspect(ctx context.Context, t transaction) (identity, error) {
	if err := m.watchReady(ctx); err != nil {
		return identity{}, err
	}
	if err := m.masked(ctx); err != nil {
		return identity{}, err
	}
	if err := m.noConflict(ctx); err != nil {
		return identity{}, err
	}
	u, err := m.query(ctx, core)
	wantEnabled := t.Phase == committed && t.Original.Enabled
	if err != nil || !u.running() || !u.available() || (u.enabled == "enabled") != wantEnabled || u.invocation != t.Invocation || !onlyDaemon(ctx, u.pid) {
		return identity{}, errConflict
	}
	id, _, err := observe(ctx, u, true, "", t.preserves())
	if err == nil {
		err = privateFullState(newDir)
	}
	return id, err
}

func (m linuxHost) enableFull(ctx context.Context, t transaction) error {
	if err := m.prepareRevert(ctx, t); err != nil {
		return err
	}
	if err := m.journal.verifyBackups(ctx, t); err != nil {
		return err
	}
	return m.services.duringTrial(m, t).enableFull(ctx, t)
}

func (m linuxHost) prepareRevert(ctx context.Context, t transaction) error {
	if err := checkKit(ctx); err != nil {
		return err
	}
	if err := m.watchReady(ctx); err != nil {
		return err
	}
	if err := m.masked(ctx); err != nil {
		return err
	}
	b, err := originalFiles(ctx)
	if err != nil {
		return err
	}
	defer b.clear()
	if b.installation != t.Original.Installation || b.sum() != t.Stopped {
		return errChanged
	}
	return nil
}

func (m linuxHost) restore(ctx context.Context, t transaction) error {
	if err := m.stopNew(ctx); err != nil {
		return err
	}
	u, err := m.query(ctx, original)
	if err != nil {
		return err
	}
	if !u.running() {
		if err := released(ctx); err != nil {
			return err
		}
	}
	b, err := originalFiles(ctx)
	if err != nil {
		return err
	}
	defer b.clear()
	if b.installation != t.Original.Installation || !u.running() && t.Stopped != "" && b.sum() != t.Stopped {
		return errChanged
	}
	if u.masked() {
		target, err := os.Readlink(unitsDir + original)
		if err != nil || target != "/dev/null" {
			return errConflict
		}
	}
	u, err = m.restartOriginal(ctx, t.Original.Enabled)
	if err != nil || !onlyDaemon(ctx, u.pid) {
		return errManager
	}
	ready, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		id, version, err := observe(ready, u, false, b.port, t.preserves())
		if err == nil {
			if id != t.Original.Identity || version != t.Original.Version {
				return errIdentity
			}
			return nil
		}
		select {
		case <-ready.Done():
			return errIdentity
		case <-time.After(time.Second):
		}
	}
}
