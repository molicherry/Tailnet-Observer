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
	for _, known := range []error{errRestore, errInvalid, errState, errExclusive, errPrivate, errBackup, errStore, errProfile, errWinGuard, errKit, errVersion, errExpired, errPending, errIdentity, errCustom, errNative, errLocal, context.Canceled, context.DeadlineExceeded} {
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
	if cmd.action == "plan" && failure == nil {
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
	case waiting, verified:
		_, err = fmt.Fprintf(w, "Rollback deadline %s or sooner after a reboot, clock change or failed check.\n", t.Start.deadline().Format(time.RFC3339))
		if err != nil || failure != nil && !errors.Is(failure, errPending) {
			return winOutput(failure, err)
		}
		if t.Phase == waiting {
			p := t.Original.Identity.Policy
			_, err = fmt.Fprintf(w, "Use the verified Full CLI on the private console for official login. Match accept-dns=%t, accept-routes=%t, shields-up=%t, unattended=%t.\nThen run observer-migrate.exe windows verify %s EXPECTED_NEW_NODE_ID\n", p.DNS, p.Routes, p.Shields, p.Unattended, t.ID)
		} else {
			_, err = fmt.Fprintf(w, "Test RDP, applications, DNS and routes before observer-migrate.exe windows confirm %s --business-verified\n", t.ID)
		}
	case committed:
		_, err = fmt.Fprintln(w, "Full confirmed. Retain both profiles, the original program, recovery service and protected backups.")
	case restored:
		_, err = fmt.Fprintln(w, "Original service, startup policy and stable identity verified. Recheck original applications.")
	default:
		_, err = fmt.Fprintln(w, "Recovery incomplete. Use the independent console and keep the protected backups.")
	}
	return winOutput(failure, err)
}
