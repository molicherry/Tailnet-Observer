// Command observer-migrate switches a supported Linux host from the original
// system service to a Full core in an isolated state directory. Standard Windows
// builds only inventory the source. The dedicated trial build registers an
// explicit local entry point. No SDK, collector or server can invoke it.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"runtime"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
)

const windowsUsage = "observer-migrate.exe check-original (Windows read-only inventory, exit 3 means migration is blocked)"

var errReadOnly = errors.New("migration blocked, read-only inventory only")
var errWizardExplained = errors.New("migration outcome displayed by the local operator")

var windowsTrialEntry func([]string, io.Writer) error

// Registered only by the ARM64 Linux appliance build. It has a different
// service manager and must never dispatch systemd update commands.
var applianceEntry func([]string, io.Writer) error

const usage = `observer-migrate (Linux amd64, local administrator only)
  check-original [--preserve]  (read-only, before staging)
  plan [--preserve]
  begin --recovery-console --baseline-verified (--preserve | --relogin)
  status
  verify RUN_ID (--same-node | EXPECTED_NEW_NODE_ID)
  confirm RUN_ID --business-verified
  rollback RUN_ID --recovery-console
  watch  (systemd timer)
  update check | update prepare --recovery-console
  update status | update begin RUN_ID --recovery-console --baseline-verified
  update confirm RUN_ID --business-verified | update rollback RUN_ID --recovery-console
  update watch RUN_ID  (independent systemd timer)
Use a separate console. With --preserve, never initiate a fresh login.
Never pass login URLs, keys or tokens. See MIGRATION.md before beginning.`

type command struct {
	action, id, expected string
	preserve             bool
	sameNode             bool
	// Only the interactive operator binds a choice to its displayed record.
	// The independent service may have already changed it during a prompt.
	prior *transaction
}

var runID = regexp.MustCompile(`^[0-9a-f]{32}$`)

func parse(args []string) (command, bool) {
	if len(args) == 0 {
		return command{}, false
	}
	cmd := command{action: args[0]}
	switch cmd.action {
	case "check-original", "plan":
		cmd.preserve = len(args) == 2 && args[1] == "--preserve"
		return cmd, len(args) == 1 || cmd.preserve
	case "status", "watch":
		return cmd, len(args) == 1
	case "begin":
		cmd.preserve = len(args) == 4 && args[3] == "--preserve"
		return cmd, len(args) == 4 && args[1] == "--recovery-console" && args[2] == "--baseline-verified" && (cmd.preserve || args[3] == "--relogin")
	case "verify", "confirm", "rollback":
		if len(args) != 3 || !runID.MatchString(args[1]) {
			return command{}, false
		}
		cmd.id = args[1]
		switch cmd.action {
		case "verify":
			if args[2] == "--same-node" {
				cmd.sameNode = true
				return cmd, true
			}
			cmd.expected = args[2]
			return cmd, ingest.ValidID(cmd.expected)
		case "confirm":
			return cmd, args[2] == "--business-verified"
		default:
			return cmd, args[2] == "--recovery-console"
		}
	}
	return command{}, false
}

func platformCommand(goos string, args []string) (command, bool) {
	if goos == "linux" && len(args) > 0 && args[0] == "update" {
		return parseLinuxUpdate(args[1:])
	}
	if goos == "linux" && len(args) == 1 && args[0] == "update-idle" {
		return command{action: "update-idle"}, true
	}
	if goos == "linux" && len(args) == 1 && args[0] == "guard-start" {
		return command{action: "guard-start"}, true
	}
	if goos == "windows" && (len(args) != 1 || args[0] != "check-original") {
		return command{}, false
	}
	return parse(args)
}

func parseLinuxUpdate(args []string) (command, bool) {
	if len(args) == 0 {
		return command{}, false
	}
	c := command{action: "update-" + args[0]}
	switch args[0] {
	case "status", "check":
		return c, len(args) == 1
	case "prepare":
		return c, len(args) == 2 && args[1] == "--recovery-console"
	}
	if len(args) < 2 || !runID.MatchString(args[1]) {
		return command{}, false
	}
	c.id = args[1]
	switch args[0] {
	case "begin":
		return c, len(args) == 4 && args[2] == "--recovery-console" && args[3] == "--baseline-verified"
	case "watch":
		return c, len(args) == 2
	case "confirm":
		return c, len(args) == 3 && args[2] == "--business-verified"
	case "rollback":
		return c, len(args) == 3 && args[2] == "--recovery-console"
	}
	return command{}, false
}

func main() {
	if applianceEntry != nil {
		if err := applianceEntry(os.Args[1:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "observer-migrate:", err)
			os.Exit(1)
		}
		return
	}
	if windowsTrialEntry != nil && len(os.Args) > 1 && os.Args[1] == "windows" {
		if err := windowsTrialEntry(os.Args[2:], os.Stdout); err != nil {
			if errors.Is(err, errWizardExplained) {
				os.Exit(4)
			}
			fmt.Fprintln(os.Stderr, "observer-migrate:", err)
			if issue, ok := err.(interface{ WindowsMigrationExit() int }); ok {
				os.Exit(issue.WindowsMigrationExit())
			}
			os.Exit(1)
		}
		return
	}
	help := usage
	if runtime.GOOS == "windows" {
		help = windowsUsage
	}
	if len(os.Args) == 2 && (os.Args[1] == "-h" || os.Args[1] == "--help") {
		fmt.Println(help)
		return
	}
	cmd, ok := platformCommand(runtime.GOOS, os.Args[1:])
	if !ok {
		fmt.Fprintln(os.Stderr, help)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	err := runLocal(ctx, cmd, os.Stdout)
	cancel()
	stop()
	if errors.Is(err, errReadOnly) {
		os.Exit(3)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "observer-migrate:", err)
		os.Exit(1)
	}
}

// Only fixed messages and non-secret transaction metadata may reach a
// terminal. In particular, the timer must not journal LocalAPI responses.
func report(w io.Writer, cmd command, t transaction, cause error) error {
	if cmd.action == "watch" {
		return cause
	}
	if cmd.action == "plan" && cause == nil {
		if cmd.preserve {
			_, err := fmt.Fprintln(w, "Same-device preflight passed. No changes. Check the independent console and original applications before begin.")
			return err
		}
		_, err := fmt.Fprintln(w, "Preflight passed. No changes. Separate login required. Confirm console access and baseline before begin.")
		return err
	}
	if t.ID == "" {
		if cause != nil {
			return cause
		}
		_, err := fmt.Fprintln(w, "No migration recorded.")
		return err
	}
	_, err := fmt.Fprintf(w, "Run %s  phase=%s  original=%s  originally-enabled=%t\n", t.ID, t.Phase, t.Original.Version, t.Original.Enabled)
	if err != nil {
		return errors.Join(cause, err)
	}
	switch t.Phase {
	case waiting, awaitingIdentity, verified:
		_, err = fmt.Fprintf(w, "Automatic rollback deadline %s (also enforced by boot clock).\n", t.Start.deadline().Format(time.RFC3339))
		if cause != nil && !errors.Is(cause, errPending) {
			return errors.Join(cause, err)
		}
		if err == nil && t.Phase == waiting && cmd.action == "begin" {
			p := t.Original.Identity.Policy
			_, err = fmt.Fprintf(w, "Use the private console for official login, then verify the new node.\n/opt/observer-full/bin/tailscale --socket=/run/tailscale/tailscaled.sock up --accept-dns=%t --accept-routes=%t --ssh=%t --shields-up=%t --timeout=10m\n", p.DNS, p.Routes, p.SSH, p.Shields)
		}
		if err == nil && t.Phase == awaitingIdentity {
			_, err = fmt.Fprintf(w, "Do not log in. Recheck the original node and address before running\n/opt/observer-full/bin/observer-migrate verify %s --same-node\n", t.ID)
		} else if err == nil && t.Phase == waiting {
			_, err = fmt.Fprintf(w, "/opt/observer-full/bin/observer-migrate verify %s EXPECTED_NEW_NODE_ID\n", t.ID)
		} else if err == nil {
			_, err = fmt.Fprintf(w, "Check original applications, access, routes and DNS before running\n/opt/observer-full/bin/observer-migrate confirm %s --business-verified\n", t.ID)
		}
	case committed:
		_, err = fmt.Fprintln(w, "Full confirmed. Keep the original service masked and retain both state directories and the private backup.")
	case restored:
		_, err = fmt.Fprintln(w, "Original service, startup policy and stable identity verified. Recheck application connectivity.")
	default:
		_, err = fmt.Fprintf(w, "Recovery incomplete. Keep the independent console. Follow MIGRATION.md and retry\n/opt/observer-full/bin/observer-migrate rollback %s --recovery-console\n", t.ID)
	}
	return errors.Join(cause, err)
}
