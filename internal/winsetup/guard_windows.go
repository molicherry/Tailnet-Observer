//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

var (
	errGuardConfig   = errors.New("recovery service configuration or process changed")
	errGuardBusy     = errors.New("recovery store unavailable or not idle")
	errGuardRestart  = errors.New("recovery service restart not verified")
	errGuardReverted = errors.New("prior recovery service restored")
	errGuardUnknown  = errors.New("recovery service needs inspection")
)

// A configured slot is not necessarily the running slot. The two can
// legitimately differ between ChangeServiceConfig and the next start.
type guardState struct {
	configured, active bool   // false = original recovery, true = updated
	instance           string // empty only for a confirmed Stopped service
	pid                uint32 // trusted only together with the running instance
}

func (s guardState) running() bool { return s.instance != "" }
func (s guardState) ready(slot bool) bool {
	return s.running() && s.configured == slot && s.active == slot
}

// Stop/start only the fixed recovery service. The VPN service is never
// opened for writing by setup. Callers must already pin both signed kits.
type guardControl struct {
	idle  func(context.Context) (io.Closer, error)
	read  func(context.Context) (guardState, error)
	point func(context.Context, bool) error
	stop  func(context.Context, guardState) error
	start func(context.Context, bool) (guardState, error)
}

// Exclude a concurrent begin while changing the pointer. The old operator
// requires its own configured path AND live process, so it cannot approve
// a trial after this change. Release writer.lock before SCM Stop: the old
// service must acquire that lock for its final sweep. wizard.lock is held
// across the whole operation, but never while the user is deciding.
func (g guardControl) configure(ctx context.Context, expected guardState, slot bool, touched *bool) (out guardState, err error) {
	lock, err := g.idle(ctx)
	if err != nil {
		return guardState{}, err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	have, err := g.read(ctx)
	if err != nil || have != expected || ctx.Err() != nil {
		return guardState{}, errGuardConfig
	}
	if have.configured != slot {
		*touched = true
		if err := g.point(ctx, slot); err != nil {
			return guardState{}, err
		}
		have.configured = slot
	}
	if after, err := g.read(ctx); err != nil || after != have || ctx.Err() != nil {
		return guardState{}, errGuardConfig
	}
	return have, nil
}

func (g guardControl) switchTo(ctx context.Context, s guardState, slot bool, touched *bool) error {
	next, err := g.configure(ctx, s, slot, touched)
	if err != nil {
		return err
	}
	if next.ready(slot) {
		return nil
	}
	if next.running() {
		*touched = true
		if err := g.stop(ctx, next); err != nil {
			return err
		}
	}
	// Revalidate the vault after the old guard's final sweep and keep
	// it locked until the new loop starts. Its first watch tolerates a
	// busy writer, the subsequent wizard requires a live fresh pulse.
	return g.startIdle(ctx, slot, touched)
}

func (g guardControl) startIdle(ctx context.Context, slot bool, touched *bool) (err error) {
	lock, err := g.idle(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	s, err := g.read(ctx)
	if err != nil || s.configured != slot || s.running() || ctx.Err() != nil {
		return errGuardConfig
	}
	*touched = true
	first, err := g.start(ctx, slot)
	if err != nil || !first.ready(slot) {
		return errGuardRestart
	}
	if second, err := g.read(ctx); err != nil || second != first || ctx.Err() != nil {
		return errGuardRestart
	}
	return nil
}

func (g guardControl) activate(ctx context.Context, before guardState) error {
	var touched bool
	err := g.switchTo(ctx, before, true, &touched)
	if err == nil || !touched {
		return err
	}
	// A failed or timed out call may already have taken effect. Do not
	// undo a successful new start, a new transaction or another process.
	repair, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	now, e := g.read(repair)
	if e != nil || now.running() && (now.instance != before.instance || now.active != before.active) {
		return errors.Join(errGuardUnknown, err)
	}
	if e := g.switchTo(repair, now, false, &touched); e != nil {
		return errors.Join(errGuardUnknown, err, e)
	}
	return errors.Join(errGuardReverted, err)
}

func withGuard(ctx context.Context, change bool, use func(*mgr.Service) error) (err error) {
	return withGuardService(ctx, windowsfull.RecoveryService, change, use)
}

func withGuardService(ctx context.Context, name string, change bool, use func(*mgr.Service) error) (err error) {
	if name != windowsfull.RecoveryService && (name != windowsfull.MaintenanceService || change) {
		return errGuardConfig
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return errGuardConfig
	}
	defer func() { err = errors.Join(err, windows.CloseServiceHandle(m)) }()
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return errGuardConfig
	}
	rights := uint32(windows.SERVICE_QUERY_STATUS | windows.SERVICE_QUERY_CONFIG)
	if change {
		rights |= windows.SERVICE_CHANGE_CONFIG | windows.SERVICE_START | windows.SERVICE_STOP
	}
	h, err := windows.OpenService(m, n, rights)
	if err != nil {
		return errGuardConfig
	}
	s := mgr.Service{Name: name, Handle: h}
	defer func() { err = errors.Join(err, s.Close()) }()
	return use(&s)
}

func slotFor(p windowsfull.TrialPaths, path string) (bool, error) {
	for _, updated := range []bool{false, true} {
		if strings.EqualFold(path, windowsfull.RecoveryCommand(p.RecoverySlot(updated).Recovery)) {
			return updated, nil
		}
	}
	return false, errGuardConfig
}

func configuredSlot(ctx context.Context, p windowsfull.TrialPaths) (windowsfull.TrialPaths, error) {
	var selected windowsfull.TrialPaths
	err := withGuard(ctx, false, func(s *mgr.Service) error {
		c, e := s.Config()
		if e != nil || ctx.Err() != nil {
			return errGuardConfig
		}
		for _, slot := range []windowsfull.TrialPaths{p.QualitySlot(), p.PathSlot(), p.Release25dSlot(), p.CollectorSlot(), p.RefreshSlot()} {
			if strings.EqualFold(c.BinaryPathName, windowsfull.RecoveryCommand(slot.Recovery)) {
				selected = slot
				return nil
			}
		}
		updated, e := slotFor(p, c.BinaryPathName)
		selected = p.RecoverySlot(updated)
		return e
	})
	return selected, err
}

type nativeGuard struct {
	p       windowsfull.TrialPaths
	service *mgr.Service
	refresh bool
}

func (g nativeGuard) slot(next bool) windowsfull.TrialPaths {
	if g.refresh || g.p.UsesRefreshRecovery() {
		if next {
			return g.p.RefreshSlot()
		}
		if g.p.UsesRefreshRecovery() {
			return g.p.RecoverySlot(false)
		}
		return g.p
	}
	if g.p.UsesQualityRecovery() || g.p.UsesPathRecovery() || g.p.Uses25dRecovery() || g.p.UsesCollectorRecovery() {
		if next {
			return g.p
		}
		return g.p.RecoverySlot(false)
	}
	return g.p.RecoverySlot(next)
}

func (g nativeGuard) match(path string) (bool, error) {
	for _, next := range []bool{false, true} {
		if strings.EqualFold(windowsfull.RecoveryCommand(g.slot(next).Recovery), path) {
			return next, nil
		}
	}
	return false, errGuardConfig
}

func (g nativeGuard) snapshot(ctx context.Context) (guardState, error) {
	s := g.service
	c, e1 := s.Config()
	a, e2 := s.RecoveryActions()
	restart, e3 := s.RecoveryActionsOnNonCrashFailures()
	st, e4 := s.Query()
	target, e5 := g.match(c.BinaryPathName)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || e5 != nil || !restart || ctx.Err() != nil ||
		!windowsfull.ReliableRecovery(c, a, g.slot(target).Recovery) {
		return guardState{}, errGuardConfig
	}
	out := guardState{configured: target}
	switch st.State {
	case svc.Stopped:
		if st.ProcessId != 0 {
			return guardState{}, errGuardConfig
		}
	case svc.Running:
		if st.ProcessId == 0 || st.Accepts&svc.AcceptStop == 0 {
			return guardState{}, errGuardConfig
		}
		for _, slot := range []bool{target, !target} {
			if id, e := g.slot(slot).RecoveryInstance(ctx, st.ProcessId); e == nil && id != "" {
				out.active, out.instance, out.pid = slot, id, st.ProcessId
				break
			}
		}
		if !out.running() {
			return guardState{}, errGuardConfig
		}
	default:
		return guardState{}, errGuardConfig
	}
	last, err := s.Query()
	check, e := s.Config()
	if err != nil || e != nil || last.State != st.State || last.ProcessId != st.ProcessId || check.BinaryPathName != c.BinaryPathName || ctx.Err() != nil {
		return guardState{}, errGuardConfig
	}
	return out, nil
}

func (g nativeGuard) point(ctx context.Context, slot bool) error {
	path, err := windows.UTF16PtrFromString(windowsfull.RecoveryCommand(g.slot(slot).Recovery))
	if err != nil || ctx.Err() != nil {
		return errGuardConfig
	}
	// Only BinaryPathName changes. Keep start policy, account, failure
	// actions, security descriptor and all other configuration intact.
	const same = windows.SERVICE_NO_CHANGE
	if windows.ChangeServiceConfig(g.service.Handle, same, same, same, path, nil, nil, nil, nil, nil, nil) != nil {
		return errGuardConfig
	}
	return nil
}

// ControlService can return before the service reports StopPending. Poll the
// same SCM handle, without issuing a second command. A stopped PID is not a
// process identity: require the original, pinned process to exit as well.
// https://learn.microsoft.com/windows/win32/api/winsvc/nf-winsvc-queryservicestatusex
type guardTransition struct {
	query  func() (svc.Status, error)
	oldPID uint32 // nonzero only while stopping
	exited func() (bool, error)
}

func (w guardTransition) wait(parent context.Context) error {
	stopping := w.oldPID != 0
	if stopping != (w.exited != nil) {
		return errGuardConfig
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	pending := false
	for ctx.Err() == nil {
		st, e := w.query()
		if e != nil || ctx.Err() != nil {
			return errGuardRestart
		}
		switch st.State {
		case svc.Running:
			if st.ProcessId == 0 || stopping && (pending || st.ProcessId != w.oldPID) {
				return errGuardRestart
			}
			if !stopping {
				return nil // start() verifies the image and instance again
			}
		case svc.Stopped:
			if st.Win32ExitCode != 0 || st.ServiceSpecificExitCode != 0 || !stopping && pending {
				return errGuardRestart
			}
			if stopping {
				pending = true
				done, err := w.exited()
				if err != nil {
					return errGuardRestart
				}
				if done && st.ProcessId == 0 {
					return nil
				}
			}
		case svc.StopPending, svc.StartPending:
			if (st.State == svc.StopPending) != stopping {
				return errGuardRestart
			}
			pending = true
		default:
			return errGuardRestart
		}
		select {
		case <-ctx.Done():
			return errGuardRestart
		case <-tick.C:
		}
	}
	return errGuardRestart
}

func (g nativeGuard) stop(ctx context.Context, expected guardState) (err error) {
	if expected.pid == 0 || ctx.Err() != nil {
		return errGuardConfig
	}
	process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, expected.pid)
	if err != nil {
		return errGuardConfig
	}
	defer func() { err = errors.Join(err, windows.CloseHandle(process)) }()
	if s, e := g.snapshot(ctx); e != nil || !s.running() || s != expected || ctx.Err() != nil {
		return errGuardConfig
	}
	if _, err := g.service.Control(svc.Stop); err != nil {
		return errGuardRestart
	}
	w := guardTransition{query: g.service.Query, oldPID: expected.pid, exited: func() (bool, error) {
		status, err := windows.WaitForSingleObject(process, 0)
		return status == windows.WAIT_OBJECT_0, err
	}}
	return w.finishStop(ctx)
}

// If cancellation races an accepted stop, reconcile the in-flight command
// before activate attempts to restore the previous guard. Never advance the
// upgrade on a cancelled request.
func (w guardTransition) finishStop(ctx context.Context) error {
	err := w.wait(ctx)
	if ctx.Err() != nil && err != nil {
		return errors.Join(ctx.Err(), err, w.wait(context.WithoutCancel(ctx)))
	}
	return err
}

func (g nativeGuard) start(ctx context.Context, slot bool) (guardState, error) {
	if s, e := g.snapshot(ctx); e != nil || s.running() || s.configured != slot || ctx.Err() != nil {
		return guardState{}, errGuardConfig
	}
	if g.service.Start() != nil || (guardTransition{query: g.service.Query}).wait(ctx) != nil {
		return guardState{}, errGuardRestart
	}
	return g.snapshot(ctx)
}
