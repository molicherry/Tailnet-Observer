//go:build windows && amd64 && observer_migration

package main

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

func (h nativeWindows) wizard(parent context.Context, restoreOnly, independent bool, out io.Writer) error {
	// A separate wizard lock must never exclude the guard's periodic sweep.
	for _, dir := range []string{filepath.Dir(h.paths.Recovery), h.vault.dir} {
		if err := h.vault.access.directory(parent, dir, false); err != nil {
			return showWizardResult(out, transaction{}, err)
		}
	}
	f, err := h.vault.open(winWizardLock, windows.GENERIC_WRITE, 0, windows.OPEN_ALWAYS)
	if err != nil {
		return showWizardResult(out, transaction{}, err)
	}
	w := winWizard{run: h.run, prepare: h.prepareWizardGuard, node: h.wizardNode, ask: wizardAsk, restoreOnly: restoreOnly, independent: independent}
	t, err := w.open(parent)
	err = errors.Join(err, f.Close(), parent.Err())
	if independent && err == nil && t.Phase == committed {
		return writeOwnershipReceipt(out, t)
	}
	return showWizardResult(out, t, err)
}

func writeOwnershipReceipt(out io.Writer, t transaction) error {
	if !t.valid() || !t.preserves() || t.Phase != committed {
		return errState
	}
	line := windowsfull.OwnershipReceipt(t.ID, t.Original.Version)
	if line == "" {
		return errState
	}
	n, err := io.WriteString(out, line)
	if n != len(line) || err != nil {
		return errors.Join(errState, err)
	}
	return nil
}

// Only provision a missing recovery service on a fresh signed deployment.
// Never reconfigure, delete, restart or substitute a pre-existing service.
func (h nativeWindows) prepareWizardGuard(ctx context.Context, prior transaction) (err error) {
	pins := new(windowsfull.TrialLock)
	defer func() { err = errors.Join(err, pins.Close()) }()
	if _, _, e := pins.VerifyPreservedTrial(ctx, h.paths, h.key); e != nil {
		return errKit
	}
	if prior.ID != "" {
		return h.guard(ctx)
	}
	r, err := h.run(ctx, command{action: "status"})
	if err != nil || r != prior || ctx.Err() != nil {
		return errState
	}
	return h.createRecoveryService(ctx)
}

func (h nativeWindows) createRecoveryService(ctx context.Context) (err error) {
	name, display := h.paths.GuardName(), "Tailnet Observer Recovery"
	if h.paths.UsesMaintenance() {
		display = "Tailnet Observer Update Recovery"
	}
	m, e := mgr.Connect()
	if e != nil {
		return errWinGuard
	}
	defer func() { err = errors.Join(err, m.Disconnect()) }()
	s, e := m.OpenService(name)
	if e == nil {
		if s.Close() != nil {
			return errWinGuard
		}
		if h.paths.UsesMaintenance() {
			return errWinGuard
		}
		return h.guard(ctx)
	}
	if !errors.Is(e, windows.ERROR_SERVICE_DOES_NOT_EXIST) || ctx.Err() != nil {
		return errWinGuard
	}
	cfg := mgr.Config{
		ServiceType: windows.SERVICE_WIN32_OWN_PROCESS, StartType: windows.SERVICE_AUTO_START,
		ErrorControl: windows.SERVICE_ERROR_NORMAL, DisplayName: display,
	}
	s, e = m.CreateService(name, h.paths.Recovery, cfg, "windows", "guard")
	if e != nil {
		return errWinGuard
	}
	defer func() { err = errors.Join(err, s.Close()) }()
	actions := []mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: 5 * time.Second}}
	if s.SetRecoveryActions(actions, 86400) != nil || s.SetRecoveryActionsOnNonCrashFailures(true) != nil || ctx.Err() != nil {
		return errors.Join(errWinGuard, s.Delete())
	}
	c, e1 := s.Config()
	a, e2 := s.RecoveryActions()
	restart, e3 := s.RecoveryActionsOnNonCrashFailures()
	if e1 != nil || e2 != nil || e3 != nil || !restart || !reliableRecovery(c, a, h.paths.Recovery) || ctx.Err() != nil {
		return errors.Join(errWinGuard, s.Delete())
	}
	// Once start has been requested the outcome may be uncertain. Leave the
	// independently verifiable recovery service in place even on timeout.
	if s.Start() != nil {
		return errWinGuard
	}
	wait, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, e := h.guardInstance(wait); e == nil {
			return h.guard(wait)
		}
		select {
		case <-wait.Done():
			return errWinGuard
		case <-tick.C:
		}
	}
}
