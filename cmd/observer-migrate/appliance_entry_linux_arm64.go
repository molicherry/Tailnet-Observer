package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const bbUsage = `Tailnet Observer Full · Linux ARM64 BusyBox
  prepare                                 stage programs only, no VPN change
  check-original [--preserve] | plan [--preserve] | status
  begin --recovery-console --baseline-verified (--relogin | --preserve)
  verify RUN_ID (EXPECTED_NEW_NODE_ID | --same-node)
  confirm RUN_ID --business-verified
  rollback RUN_ID --recovery-console
  monitor join SERVER_IP SERVER_NODE_ID TAILNET_ID [--https DOMAIN]
  monitor status | monitor off | monitor on
  check-monitor-update [SERVER_IP SERVER_NODE_ID TAILNET_ID [--https DOMAIN]]
  install-monitor-update SERVER_IP SERVER_NODE_ID TAILNET_ID [--https DOMAIN]
Read BUSYBOX.md first. Use an independent console for all changes.
Run plan --preserve to check the original identity without changing the VPN.
Never sign in during a same-node trial. --relogin explicitly creates a different node.
Only a confirmed run starts Full on reboot. Do not pass keys or login URLs.`

func init() { applianceEntry = bbMain }

func bbMain(args []string, out io.Writer) error {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		_, err := fmt.Fprintln(out, bbUsage)
		return err
	}
	if len(args) == 0 || os.Getuid() != 0 || os.Geteuid() != 0 || unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}) != nil ||
		unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) != nil {
		return errBBPlatform
	}
	unix.Umask(0077)
	parent, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGHUP, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	if args[0] == "prepare" && len(args) == 1 {
		if busyBoxPrevious != "" || busyBoxWriterPin != "" {
			return errBBUpdate
		}
		return bbPrepare(ctx, out)
	}
	if args[0] == "check-monitor-update" || args[0] == "install-monitor-update" {
		return bbUpdateMonitor(ctx, args, out)
	}
	if bbHost() != nil {
		return errBBPlatform
	}
	if args[0] == bbWatch && len(args) == 2 {
		return bbSupervise(parent, args[1])
	}
	cmd, ok := parse(args)
	if !ok {
		if (args[0] == "start" || args[0] == "stop") && len(args) == 1 && os.Args[0] == bbInit+"/"+bbService ||
			args[0] == "monitor" && len(args) > 1 {
			cmd = command{action: args[0]}
		} else {
			return errors.New(bbUsage)
		}
	}
	switch cmd.action {
	case "begin", "verify", "confirm", "rollback", "monitor":
		if cmd.action != "monitor" || len(args) != 2 || args[1] != "status" {
			if !bbTTY() {
				return errBBConsole
			}
		}
	case "watch":
		// The detached watchdog is the only recovery timer.
		return errState
	}
	m := bbNative(cmd.preserve)
	return m.run(ctx, cmd, args[1:], out)
}

func bbHost() error {
	return bbHostAt(bbRoot)
}

func bbHostAt(root string) error {
	if root != bbRoot && root != bbUpdateStage {
		return errBBPlatform
	}
	operator := root + "/observer-migrate"
	exe, e := os.Executable()
	pid1, err := os.Readlink("/proc/1/exe")
	if e != nil || exe != operator || err != nil || pid1 != "/bin/busybox" || !bbMissing("/.dockerenv") ||
		!bbMissing("/run/.containerenv") || !bbMissing("/run/systemd/system") ||
		safeDir(root, false) != nil || persistentDir(bbControl) != nil || !digest.MatchString(busyBoxManifest) {
		return errBBPlatform
	}
	for _, name := range []string{"net", "mnt", "pid"} {
		host, x := os.Stat("/proc/1/ns/" + name)
		self, y := os.Stat("/proc/self/ns/" + name)
		if x != nil || y != nil || !os.SameFile(host, self) {
			return errBBPlatform
		}
	}
	f, e1 := os.Lstat(operator)
	running, e2 := os.Stat("/proc/self/exe")
	if e1 != nil || e2 != nil || !trusted(f, false) || !os.SameFile(f, running) || f.Mode().Perm() != 0700 {
		return errBBPlatform
	}
	return nil
}

func bbTTY() bool {
	// A tty cannot by itself prove out-of-band access. The operator still
	// has to verify the independent console and the original business path.
	_, a := unix.IoctlGetTermios(0, unix.TCGETS)
	_, b := unix.IoctlGetTermios(1, unix.TCGETS)
	return a == nil && b == nil
}

func (m bbMachine) run(ctx context.Context, cmd command, extra []string, out io.Writer) (err error) {
	lock, e := m.lock()
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, closeFile(lock)) }()
	t, e := m.load()
	if e != nil {
		return e
	}
	switch cmd.action {
	case "start":
		if !t.valid() {
			return errInvalid
		}
		if _, on, e := m.boot.read(t.ID); e != nil || !on {
			return errBBBoot
		}
		return bbEnsureGuard(ctx, t)
	case "stop":
		return m.shutdown(ctx, t)
	case "monitor":
		return m.monitor(ctx, t, extra, out)
	case "check-original":
		cmd.action = "plan"
	}
	e = execute(ctx, m, &t, cmd)
	if err = bbReport(out, cmd, t, e); err != nil {
		return err
	}
	if cmd.action == "status" && t.ID != "" && t.Phase != restored {
		health := "unverified"
		if bbGuardLive(t) {
			health = "running"
			data, x := readFile(bbRuntime+"/health", true, 128)
			if x == nil {
				for _, s := range []string{"ready", "check-monitor", "recovering", "waiting-for-core", "check-system"} {
					if string(data) == t.ID+" "+s+"\n" {
						health = s
					}
				}
			}
		}
		if _, err = fmt.Fprintln(out, "Watchdog:", health); err != nil {
			return err
		}
		if t.Phase == committed {
			return m.monitor(ctx, t, []string{"status"}, out)
		}
	}
	return nil
}

func bbReport(out io.Writer, cmd command, t transaction, cause error) error {
	if cmd.action == "plan" && cause == nil && !cmd.preserve {
		_, err := fmt.Fprintln(out, "Original preflight passed. No changes. To keep this node, run", bbOperator, "plan --preserve. Use --relogin only if you want a different node.")
		return err
	}
	if cmd.action == "plan" && cmd.preserve && errors.Is(cause, errPreserve) {
		_, err := fmt.Fprintln(out, "Cannot verify this build for same-node takeover. No changes. Keep the original running and check both programs against BUSYBOX.md.")
		return errors.Join(cause, err)
	}
	var buf bytes.Buffer
	err := report(&buf, cmd, t, cause)
	if t.Phase == committed {
		buf.Reset()
		fmt.Fprintln(&buf, "Run", t.ID, "phase=committed")
		fmt.Fprintln(&buf, "Full confirmed. Keep the original startup script, state and backups intact. Use monitor status to check reporting.")
	}
	text := strings.ReplaceAll(buf.String(), kitDir+"/bin/observer-migrate", bbOperator)
	text = strings.ReplaceAll(text, "MIGRATION.md", "BUSYBOX.md")
	_, writeErr := io.WriteString(out, text)
	return errors.Join(err, writeErr)
}
