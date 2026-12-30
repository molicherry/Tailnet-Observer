//go:build windows && amd64 && observer_migration

package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	kitrelease "github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

var trialPublicKey string
var recoveryRole string

func init() { windowsTrialEntry = runWindowsTrial }

const trialHelp = `observer-migrate.exe windows (separate local migration build, x64)
  wizard [--restore-only]  (local interactive preserve-identity installation or rollback)
  plan [--preserve-identity]
  begin --recovery-console --baseline-verified (--relogin | --preserve-identity)
  status
  check-restored (signed, read-only 25d compatibility check)
  verify RUN_ID EXPECTED_NODE_ID  (original ID for --preserve-identity)
  confirm RUN_ID --business-verified
  rollback RUN_ID --recovery-console
  update-check | update-start --recovery-console
  update-confirm --business-verified | update-rollback --recovery-console
  managed-check | managed-current | managed-start RUN_ID --recovery-console
  managed-confirm RUN_ID --business-verified | managed-rollback RUN_ID --recovery-console
  managed-recover --recovery-console (rollback only)
  guard  (pre-installed independent Windows service only)
No paths, login URLs, passwords or tokens. Use a separate recovery console.`

var errTrialDenied = errors.New("the dedicated trusted Windows kit, local administrator and supported Windows x64 host are required")

func trialCommand(args []string) (command, bool) {
	if len(args) == 1 && (args[0] == "managed-check" || args[0] == "managed-current") || len(args) == 2 && args[0] == "managed-recover" && args[1] == "--recovery-console" {
		return command{action: args[0]}, true
	}
	if len(args) == 3 && runID.MatchString(args[1]) && ((args[0] == "managed-start" || args[0] == "managed-rollback") && args[2] == "--recovery-console" || args[0] == "managed-confirm" && args[2] == "--business-verified") {
		return command{action: args[0], id: args[1]}, true
	}
	if len(args) == 1 && args[0] == "update-check" ||
		len(args) == 2 && ((args[0] == "update-start" || args[0] == "update-rollback") && args[1] == "--recovery-console" ||
			args[0] == "update-confirm" && args[1] == "--business-verified") {
		return command{action: args[0]}, true
	}
	if len(args) == 2 && args[0] == "wizard" && args[1] == "--restore-only" {
		return command{action: "wizard-restore"}, true
	}
	if len(args) == 2 && args[0] == "wizard" && args[1] == "--prepare-independent" {
		return command{action: "wizard-independent"}, true
	}
	if len(args) == 2 && args[0] == "plan" && args[1] == "--preserve-identity" ||
		len(args) == 4 && args[0] == "begin" && args[1] == "--recovery-console" && args[2] == "--baseline-verified" && args[3] == "--preserve-identity" {
		return command{action: args[0], preserve: true}, true
	}
	if len(args) == 1 && (args[0] == "guard" || args[0] == "wizard" || args[0] == "check-restored") {
		return command{action: args[0]}, true
	}
	c, ok := parse(args)
	if !ok || c.action == "watch" || c.action == "check-original" {
		return command{}, false
	}
	return c, true
}

func localTrial(ctx context.Context, guard bool) (nativeWindows, error) {
	if !digest.MatchString(trialPublicKey) || strings.Trim(trialPublicKey, "0") == "" {
		return nativeWindows{}, errTrialDenied
	}
	key, err := hex.DecodeString(trialPublicKey)
	if err != nil {
		return nativeWindows{}, errTrialDenied
	}
	p, err := windowsfull.LocalTrialPaths()
	if err != nil {
		return nativeWindows{}, errTrialDenied
	}
	exe, err := os.Executable()
	if err == nil && strings.EqualFold(exe, p.RecoverySlot(true).Recovery) {
		p = p.RecoverySlot(true)
	} else if err == nil && strings.EqualFold(exe, p.RefreshSlot().Recovery) {
		p = p.RefreshSlot()
	} else if err == nil && strings.EqualFold(exe, p.Maintenance().Recovery) {
		p = p.Maintenance()
	}
	if err != nil || !strings.EqualFold(exe, p.Recovery) || windowsfull.TrialLocation(ctx, exe, false) != "present" ||
		p.UsesMaintenance() != (recoveryRole == "managed-v1") {
		return nativeWindows{}, errTrialDenied
	}
	fromSCM, err := svc.IsWindowsService()
	if err != nil || fromSCM != guard {
		return nativeWindows{}, errTrialDenied
	}
	access, err := adminAccess()
	if err != nil {
		return nativeWindows{}, errTrialDenied
	}
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil || user.User.Sid.IsWellKnown(windows.WinLocalSystemSid) != guard {
		return nativeWindows{}, errTrialDenied
	}
	if !guard {
		member, e := windows.Token(0).IsMember(access.principal)
		if e != nil || !member || !token.IsElevated() {
			return nativeWindows{}, errTrialDenied
		}
	}
	// The operator must check this program out of band before installing it.
	// The recovery release and candidate have distinct signed target versions.
	if kitrelease.Verify(ctx, filepath.Dir(exe), kitrelease.Target{Version: kitrelease.WindowsRecovery, Arch: "amd64"}, key) != nil {
		return nativeWindows{}, errTrialDenied
	}
	if p.UsesUpdatedRecovery() || p.UsesRefreshRecovery() || p.UsesMaintenance() {
		var pins windowsfull.TrialLock
		verifyFn := pins.VerifyWizard
		if p.UsesMaintenance() {
			if qualityManifest != windowsupdate.Full {
				return nativeWindows{}, errTrialDenied
			}
			verifyFn = pins.VerifyMaintenance
		}
		verify := verifyFn(ctx, filepath.Dir(exe), key)
		if errors.Join(verify, pins.Close()) != nil || !windowsfull.TrialDirectory(ctx, access.principal, filepath.Dir(exe), false) {
			return nativeWindows{}, errTrialDenied
		}
	}
	return nativeWindows{paths: p, vault: winVault{p.Private, access}, key: key}, nil
}

func runWindowsTrial(args []string, w io.Writer) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		_, err := fmt.Fprintln(w, trialHelp)
		return err
	}
	cmd, ok := trialCommand(args)
	if !ok {
		return errors.New(trialHelp)
	}
	parent, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	if cmd.action == "check-restored" {
		// This is a separate read-only entry, never a portable localTrial.
		// It cannot open the writer lock or reach the migration dispatcher.
		if err := checkRestoredOnly(ctx); err != nil {
			return restoredFailure(err)
		}
		_, err := fmt.Fprintln(w, "restored-25d verified")
		return err
	}
	wizard := cmd.action == "wizard" || cmd.action == "wizard-restore" || cmd.action == "wizard-independent"
	if cmd.action == "wizard-independent" {
		// Only the launcher's private pipe receives the per-run receipt.
		// This command never removes an installation or skips a prompt.
		typ, err := windows.GetFileType(windows.Handle(os.Stdout.Fd()))
		if err != nil || typ != windows.FILE_TYPE_PIPE {
			return errTrialDenied
		}
	}
	host, err := localTrial(ctx, cmd.action == "guard")
	if err != nil {
		if wizard {
			return showWizardResult(w, transaction{}, errTrialDenied)
		}
		return errTrialDenied
	}
	if host.paths.UsesMaintenance() {
		if cmd.action == "guard" {
			if svc.Run(windowsfull.MaintenanceService, maintenanceGuard{host}) != nil {
				return errWinGuard
			}
			return nil
		}
		if !strings.HasPrefix(cmd.action, "managed-") {
			return errTrialDenied
		}
		if err := host.managedAction(ctx, cmd); err != nil {
			_, outErr := fmt.Fprintln(w, "managed", managedReason(err))
			return winOutput(winFailure(err), outErr)
		}
		_, outErr := fmt.Fprintln(w, cmd.action, "verified")
		return winOutput(nil, outErr)
	}
	if strings.HasPrefix(cmd.action, "managed-") {
		return errTrialDenied
	}
	if wizard {
		// No operation lock or command timeout spans a human decision.
		return host.wizard(parent, cmd.action == "wizard-restore", cmd.action == "wizard-independent", w)
	}
	if cmd.action == "guard" {
		if svc.Run(windowsfull.RecoveryService, winGuard{host}) != nil {
			return errWinGuard
		}
		return nil
	}
	t, err := winOperator(ctx, cmd, host.run)
	if strings.HasPrefix(cmd.action, "update-") {
		if err != nil {
			_, outErr := fmt.Fprintln(w, "update", managedReason(err))
			return winOutput(winFailure(err), outErr)
		}
		_, e := fmt.Fprintln(w, cmd.action, "verified")
		return winOutput(nil, e)
	}
	return winReport(w, cmd, t, err)
}
