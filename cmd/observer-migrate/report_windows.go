package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

func winFailure(err error) error {
	if err == nil {
		return nil
	}
	for _, known := range []error{errRestore, errInvalid, errState, errExclusive, errPrivate, errBackup, errStore, errProfile, errWinGuard, errKit, errPreserve, errVersion, errExpired, errPending, errIdentity, errCustom, errNative, errLocal, context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, known) {
			return known
		}
	}
	return errors.New("local Windows migration failed, check the independent console")
}

var errWinOutput = errors.New("could not display the local migration result")

func winOutput(failure, write error) error {
	if write != nil {
		return errors.Join(failure, errWinOutput)
	}
	return failure
}

func winReport(w io.Writer, cmd command, t transaction, cause error) error {
	failure := winFailure(cause)
	if t.ID != "" && !t.valid() {
		return errInvalid
	}
	if errors.Is(cause, errWinResultUnknown) {
		_, err := fmt.Fprintln(w, "The current recovery record could not be verified for this run. Check windows status on the independent console. Do not repeat rollback.")
		return winOutput(failure, err)
	}
	if failure != nil && cmd.preserve && (cmd.action == "plan" || cmd.action == "begin") &&
		(t.ID == "" || t.Phase == restored) && (errors.Is(failure, errPreserve) || errors.Is(failure, errStore) || errors.Is(failure, errIdentity) || errors.Is(failure, errKit)) {
		if _, err := fmt.Fprintln(w, "Same-device trial unavailable. Keep the original client. For a new login, separately verify the fresh-identity release and use --relogin."); err != nil {
			return winOutput(failure, err)
		}
	}
	if cmd.action == "plan" && failure == nil {
		if cmd.preserve {
			_, err := fmt.Fprintln(w, "Same-device identity checks passed. No service change. Record the original stable node ID independently and verify recovery access and applications.")
			return winOutput(nil, err)
		}
		_, err := fmt.Fprintln(w, "Verified the local trial requirements. No service change. Confirm recovery access and original applications before beginning.")
		return winOutput(nil, err)
	}
	if t.ID == "" {
		if failure != nil {
			return failure
		}
		_, err := fmt.Fprintln(w, "No trial recorded.")
		return winOutput(nil, err)
	}
	if _, err := fmt.Fprintf(w, "Run %s  phase=%s  original=%s  automatic=%t\n", t.ID, t.Phase, t.Original.Version, t.Original.Enabled); err != nil {
		return winOutput(failure, err)
	}
	var err error
	switch t.Phase {
	case waiting, awaitingIdentity, verified:
		_, err = fmt.Fprintf(w, "Rollback deadline %s or sooner after a reboot, clock change or failed check.\n", t.Start.deadline().Format(time.RFC3339))
		if err != nil || failure != nil && !errors.Is(failure, errPending) {
			return winOutput(failure, err)
		}
		if t.Phase == awaitingIdentity {
			_, err = fmt.Fprintf(w, "Check the original device and addresses from a trusted peer. Do not sign in or out.\nThen run observer-migrate.exe windows verify %s EXPECTED_ORIGINAL_NODE_ID\n", t.ID)
		} else if t.Phase == waiting {
			p := t.Original.Identity.Policy
			_, err = fmt.Fprintf(w, "Use the verified Full CLI on the private console for official login. Match accept-dns=%t, accept-routes=%t, shields-up=%t, unattended=%t.\nThen run observer-migrate.exe windows verify %s EXPECTED_NEW_NODE_ID\n", p.DNS, p.Routes, p.Shields, p.Unattended, t.ID)
		} else {
			_, err = fmt.Fprintf(w, "Test RDP, applications, DNS and routes before observer-migrate.exe windows confirm %s --business-verified\n", t.ID)
		}
	case committed:
		if t.preserves() {
			_, err = fmt.Fprintln(w, "Full confirmed on the original device. Retain the shared state, handoff record, original program, recovery service and protected backups.")
		} else {
			_, err = fmt.Fprintln(w, "Full confirmed. Retain both profiles, the original program, recovery service and protected backups.")
		}
	case restored:
		if t.Attempts > 0 {
			attempts := "attempts"
			if t.Attempts == 1 {
				attempts = "attempt"
			}
			if _, err = fmt.Fprintf(w, "Recovery completed after %d failed %s.\n", t.Attempts, attempts); err != nil {
				return winOutput(failure, err)
			}
		}
		_, err = fmt.Fprintln(w, "Original service, startup policy and stable identity verified. Recheck original applications.")
	case recovering:
		if errors.Is(cause, errWinOriginalTimeout) {
			if _, err = fmt.Fprintln(w, "The original service started but its readiness check timed out."); err != nil {
				return winOutput(failure, err)
			}
		}
		_, err = fmt.Fprintf(w, "Recovery is pending (%d of %d failed attempts). Check this run with observer-migrate.exe windows status from the independent console. Do not repeat rollback or stop the recovery service.\n", t.Attempts, maxAttempts)
	case rescue:
		_, err = fmt.Fprintf(w, "Recovery stopped (%d of %d failed attempts). Use the independent console and retain the protected backups.\n", t.Attempts, maxAttempts)
	default:
		_, err = fmt.Fprintln(w, "Recovery incomplete. Use the independent console and keep the protected backups.")
	}
	return winOutput(failure, err)
}
