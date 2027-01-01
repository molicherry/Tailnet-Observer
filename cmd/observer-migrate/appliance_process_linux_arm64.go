package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func bbEnv() []string {
	return []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C", "HOME=/", "GOMAXPROCS=2"}
}

func bbNow() (stamp, error) {
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	var since unix.Timespec
	if err != nil || len(bytes.TrimSpace(boot)) != 36 || unix.ClockGettime(unix.CLOCK_BOOTTIME, &since) != nil {
		return stamp{}, errExpired
	}
	return stamp{Boot: hash(boot), Uptime: time.Duration(since.Nano()), UTC: time.Now().Unix()}, nil
}

func bbSleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type bbSpec struct {
	path string
	args []string
	user bbAccount
}

func bbOriginalSpec() bbSpec {
	return bbSpec{path: bbStock, args: []string{"--state=" + oldState, bbPort}}
}

func bbFullDir(t transaction) string { return bbControl + "/" + t.ID + "/full" }

func bbCoreSpec(t transaction) bbSpec {
	dir := bbFullDir(t)
	return bbSpec{path: fullBinary, args: []string{"--state=" + dir + "/tailscaled.state", "--statedir=" + dir, "--socket=" + socketPath, "--tun=tailscale0", bbPort}}
}

func bbGuardSpec(t transaction) bbSpec {
	return bbSpec{path: bbOperator, args: []string{bbWatch, t.ID}}
}

func bbWriterSpec(t transaction, u bbAccount, pin string) bbSpec {
	mode := "full-run"
	if pin != "" {
		mode = "busybox-run"
	}
	return bbSpec{path: bbAgent, args: []string{mode, bbWriters + "/" + t.ID}, user: u}
}

type bbProcess struct {
	pid      int
	instance string
	spec     bbSpec
}

func bbInvocation(pid int) (string, error) {
	if pid <= 1 {
		return "", errConflict
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	// comm can contain spaces and parentheses. After its final delimiter,
	// starttime (field 22) is index 19.
	last := bytes.LastIndexByte(stat, ')')
	if err != nil || last < 1 {
		return "", errConflict
	}
	f := bytes.Fields(stat[last+1:])
	if len(f) < 20 || string(f[0]) == "Z" {
		return "", errConflict
	}
	if _, err = strconv.ParseUint(string(f[19]), 10, 64); err != nil {
		return "", errConflict
	}
	now, err := bbNow()
	if err != nil {
		return "", errConflict
	}
	return hash([]byte(now.Boot + "-" + strconv.Itoa(pid) + "-" + string(f[19])))[:32], nil
}

func bbUID(proc string, want bbAccount) bool {
	data, e := os.ReadFile(proc + "/status")
	if e != nil {
		return false
	}
	seen := 0
	for line := range bytes.Lines(data) {
		if !bytes.HasPrefix(line, []byte("Uid:")) && !bytes.HasPrefix(line, []byte("Gid:")) {
			continue
		}
		f := bytes.Fields(line)
		if len(f) != 5 {
			return false
		}
		id := want.uid
		if string(f[0]) == "Gid:" {
			id = want.gid
		}
		for _, s := range f[1:] {
			if string(s) != strconv.FormatUint(uint64(id), 10) {
				return false
			}
		}
		seen++
	}
	return seen == 2
}

func (p bbProcess) verify() error {
	if p.pid <= 1 || !runID.MatchString(p.instance) {
		return errConflict
	}
	dir := "/proc/" + strconv.Itoa(p.pid)
	target, e := os.Lstat(p.spec.path)
	exe, x := os.Stat(dir + "/exe")
	if e != nil || x != nil || !trusted(target, false) || !target.Mode().IsRegular() ||
		!os.SameFile(target, exe) || !bbUID(dir, p.spec.user) {
		return errConflict
	}
	n1, e := os.Stat(dir + "/ns/net")
	n2, x := os.Stat("/proc/self/ns/net")
	if e != nil || x != nil || !os.SameFile(n1, n2) {
		return errConflict
	}
	raw, e := os.ReadFile(dir + "/cmdline")
	defer clear(raw)
	expected := strings.Join(append([]string{p.spec.path}, p.spec.args...), "\x00") + "\x00"
	if e != nil || !bytes.Equal(raw, []byte(expected)) {
		return errConflict
	}
	if v, e := bbInvocation(p.pid); e != nil || v != p.instance {
		return errConflict
	}
	return nil
}

func bbIdentifyProcess(pid int, spec bbSpec) (bbProcess, error) {
	instance, e := bbInvocation(pid)
	if e != nil {
		return bbProcess{}, e
	}
	p := bbProcess{pid, instance, spec}
	return p, p.verify()
}

// Only inspect candidate processes in the calling network namespace.
// No pidfile is authoritative and no untrusted argv is ever logged.
func bbFind(ctx context.Context, specs ...bbSpec) (bbProcess, error) {
	ns, e := os.Stat("/proc/self/ns/net")
	if e != nil || len(specs) == 0 {
		return bbProcess{}, errConflict
	}
	entries, e := os.ReadDir("/proc")
	if e != nil {
		return bbProcess{}, errConflict
	}
	var found bbProcess
	for _, entry := range entries {
		if ctx.Err() != nil {
			return bbProcess{}, ctx.Err()
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 1 || pid == os.Getpid() {
			continue
		}
		dir := "/proc/" + entry.Name()
		name, err := os.ReadFile(dir + "/comm")
		if err != nil {
			continue
		}
		comm := strings.TrimSuffix(string(name), "\n")
		match := false
		for _, s := range specs {
			base := filepath.Base(s.path)
			if comm == base[:min(15, len(base))] {
				match = true
				break
			}
		}
		if !match {
			continue
		}
		other, e := os.Stat(dir + "/ns/net")
		if errors.Is(e, fs.ErrNotExist) {
			continue
		}
		if e != nil {
			return bbProcess{}, errConflict
		}
		if !os.SameFile(ns, other) {
			continue
		}
		var p bbProcess
		ok := false
		for _, s := range specs {
			p, e = bbIdentifyProcess(pid, s)
			if e == nil {
				ok = true
				break
			}
		}
		if !ok || found.pid != 0 {
			return bbProcess{}, errConflict
		}
		found = p
	}
	return found, nil
}

func bbCheckPID(p bbProcess) bool {
	data, e := readFile(bbStockPID, true, 32)
	return e == nil && strings.TrimSpace(string(data)) == strconv.Itoa(p.pid)
}

func bbReleased(ctx context.Context) error {
	p, err := bbFind(ctx, bbOriginalSpec())
	if err != nil || p.pid != 0 || !bbMissing(socketPath) || !bbMissing("/sys/class/net/tailscale0") ||
		!bbMissing("/run/tailscale") && safeDir("/run/tailscale", false) != nil {
		return errConflict
	}
	return nil
}

// BusyBox appliances may run pre-pidfd kernels. Revalidate the pinned
// invocation just before TERM there. Never use killall, a group or SIGKILL.
func (p bbProcess) stop(ctx context.Context) error {
	if ctx.Err() != nil || p.pid <= 1 || p.pid == os.Getpid() {
		return errConflict
	}
	// Do not issue an undefined syscall on a pre-pidfd appliance kernel.
	// A seccomp denial on a kernel with pidfd support is not a fallback.
	fd, err := -1, error(unix.ENOSYS)
	var uts unix.Utsname
	if unix.Uname(&uts) != nil {
		return errConflict
	}
	release := strings.Split(unix.ByteSliceToString(uts.Release[:]), ".")
	if len(release) < 2 {
		return errConflict
	}
	major, e1 := strconv.Atoi(release[0])
	minor, e2 := strconv.Atoi(release[1])
	if e1 != nil || e2 != nil {
		return errConflict
	}
	if major > 5 || major == 5 && minor >= 3 {
		fd, err = unix.PidfdOpen(p.pid, 0)
	}
	if err == nil {
		if p.verify() != nil {
			return errors.Join(errConflict, unix.Close(fd))
		}
		err = errors.Join(unix.PidfdSendSignal(fd, unix.SIGTERM, nil, 0), unix.Close(fd))
	} else if errors.Is(err, unix.ENOSYS) {
		if p.verify() != nil {
			return errConflict
		}
		err = unix.Kill(p.pid, unix.SIGTERM)
	}
	if err != nil {
		return errConflict
	}
	return bbWaitGone(ctx, p)
}

func bbWaitGone(parent context.Context, p bbProcess) error {
	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	defer cancel()
	for {
		dir := "/proc/" + strconv.Itoa(p.pid)
		if bbMissing(dir) || bbMissing(dir+"/exe") {
			return nil
		}
		if p.verify() != nil {
			return errConflict
		}
		if bbSleep(ctx, 200*time.Millisecond) != nil {
			return errConflict
		}
	}
}

func (s bbSpec) command(ctx context.Context) *exec.Cmd {
	c := exec.CommandContext(ctx, s.path, s.args...)
	c.Env = bbEnv()
	c.Dir = "/"
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if s.user.uid != 0 {
		c.SysProcAttr.Credential = &syscall.Credential{Uid: s.user.uid, Gid: s.user.gid, Groups: []uint32{}}
	}
	return c
}

// Daemons outlive a terminal or a short supervision tick. Their lifetime is
// controlled by the durable transaction, not exec.CommandContext's Kill.
func (s bbSpec) launch(ctx context.Context, stdout io.Writer, extra ...*os.File) (bbProcess, error) {
	if ctx.Err() != nil || !filepath.IsAbs(s.path) || len(s.args) == 0 {
		return bbProcess{}, errConflict
	}
	c := s.command(context.WithoutCancel(ctx))
	c.Stdout = stdout
	c.ExtraFiles = slices.Clone(extra)
	if c.Start() != nil {
		return bbProcess{}, errConflict
	}
	pid := c.Process.Pid
	go func() {
		// Wait reaps short-lived children. A successful Wait is not proof of
		// service health. Each supervisor pass instead checks the live process.
		if c.Wait() != nil {
			return
		}
	}()
	return bbIdentifyProcess(pid, s)
}
