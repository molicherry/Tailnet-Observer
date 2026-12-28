package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

type winPulse struct {
	Instance, Nonce string
	Time            stamp
	MaxSchema       int `json:",omitempty"`
}

func (p winPulse) fresh(instance, last string, now stamp) bool {
	return p.MaxSchema == preserveSchema && runID.MatchString(p.Instance) && p.Instance == instance && runID.MatchString(p.Nonce) && p.Nonce != last &&
		p.Time.live(now) && now.UTC-p.Time.UTC <= 10 && now.Uptime-p.Time.Uptime <= 10*time.Second
}

func (h nativeWindows) pulse(ctx context.Context) error {
	instance, err := h.paths.RecoveryInstance(ctx, uint32(os.Getpid()))
	if err != nil {
		return errWinGuard
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return errWinGuard
	}
	now, err := h.clock()
	if err != nil {
		return errWinGuard
	}
	b, err := json.Marshal(winPulse{Instance: instance, Nonce: hex.EncodeToString(nonce[:]), Time: now, MaxSchema: preserveSchema})
	if err != nil || ctx.Err() != nil || h.vault.sealed(winHeartbeat, b, true) != nil {
		return errWinGuard
	}
	return nil
}

func (h nativeWindows) lastPulse() (winPulse, error) {
	raw, err := h.vault.unseal(winHeartbeat, 1024)
	if err != nil {
		return winPulse{}, errWinGuard
	}
	defer clear(raw)
	var p winPulse
	if json.Unmarshal(raw, &p) != nil {
		return winPulse{}, errWinGuard
	}
	canonical, err := json.Marshal(p)
	if err != nil || !bytes.Equal(canonical, raw) {
		return winPulse{}, errWinGuard
	}
	return p, nil
}

// Require the guard loop itself to answer SCM interrogation. A running
// process, a stale file or a previous boot is not a recovery mechanism.
// There are no repeated disk writes while the service is idle.
func (h nativeWindows) guard(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	instance, err := h.guardInstance(ctx)
	if err != nil {
		return errWinGuard
	}
	prior, err := h.lastPulse()
	if err != nil {
		return errWinGuard
	}
	err = withService(ctx, h.paths.GuardName(), windows.SERVICE_INTERROGATE, func(s *mgr.Service) error {
		_, e := s.Control(svc.Interrogate)
		return e
	})
	if err != nil {
		return errWinGuard
	}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		p, e := h.lastPulse()
		now, clockErr := h.clock()
		if e == nil && clockErr == nil && p.fresh(instance, prior.Nonce, now) {
			after, e := h.guardInstance(ctx)
			if e == nil && after == instance {
				return nil
			}
			return errWinGuard
		}
		select {
		case <-ctx.Done():
			return errWinGuard
		case <-tick.C:
		}
	}
}

func winAction(ctx context.Context, host winHost, v winVault, cmd command) (result transaction, err error) {
	lock, err := v.commandLock(ctx, cmd.action)
	if err != nil {
		return transaction{}, err
	}
	defer func() {
		if lock.Close() != nil {
			err = errors.Join(err, errPrivate)
		}
	}()
	if err := ctx.Err(); err != nil {
		return transaction{}, err
	}
	r, err := v.load()
	if err != nil {
		return transaction{}, err
	}
	t := r.Trial
	if cmd.prior != nil && t != *cmd.prior {
		return t, errState
	}
	m := &winMachine{host: host, vault: v, kit: r.Kit, preserve: t.preserves(), daemon: t.Original.Daemon}
	if h, ok := host.(nativeWindows); ok && h.paths.UsesRefreshRecovery() {
		handled, failure := h.refreshCommand(ctx, r, cmd.action)
		if handled {
			return t, failure
		}
	}
	if cmd.action == "guard-stop" {
		switch t.Phase {
		case "", committed, restored, rescue:
			return t, nil
		default:
			// A service stop is never human approval to reset the retry count.
			err = revert(m, &t, nil)
			return t, err
		}
	}
	if (cmd.action == "begin" || cmd.action == "plan") && (t.Phase == restored || t.ID == "") {
		if h, ok := host.(nativeWindows); ok && h.restoredSlot(ctx) {
			if !cmd.preserve {
				return t, errState
			}
			if err := m.verifyRestored(ctx, r); err != nil {
				return t, err
			}
			m.predecessor = &r
		}
		m.kit, m.daemon, m.preserve = "", "", cmd.preserve
	}
	err = execute(ctx, m, &t, cmd)
	return t, err
}

type winGuard struct{ host nativeWindows }

func (g winGuard) sweep(ctx context.Context, stopping bool) error {
	action := "watch"
	if stopping {
		action = "guard-stop"
	}
	t, err := g.host.run(ctx, command{action: action})
	if errors.Is(err, errExclusive) && !stopping {
		return nil
	}
	// A failed trial is a normal outcome if the rollback was recorded. A
	// recovering record gets the next of its bounded attempts on the next tick.
	if err != nil && (t.Phase == restored || !stopping && (t.Phase == recovering || t.Phase == rescue)) {
		saved, e := g.host.vault.load()
		if e == nil && saved.Trial == t {
			return nil
		}
	}
	return err
}

func (g winGuard) Execute(_ []string, requests <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	changes <- svc.Status{State: svc.StartPending, WaitHint: 20000}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if g.host.vault.access.directory(ctx, g.host.vault.dir, true) != nil || g.host.pulse(ctx) != nil {
		return true, 1
	}
	ready := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	changes <- ready
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	// Perform the first recovery check immediately after SCM startup.
	for {
		work, stop := context.WithTimeout(ctx, 2*time.Minute)
		err := g.sweep(work, false)
		stop()
		if err != nil {
			return true, 2
		}
		select {
		case req, ok := <-requests:
			if !ok {
				return true, 3
			}
			switch req.Cmd {
			case svc.Interrogate:
				if g.host.pulse(ctx) != nil {
					return true, 4
				}
				changes <- ready
			case svc.Stop, svc.Shutdown:
				changes <- svc.Status{State: svc.StopPending, WaitHint: 180000}
				// Never retry a manual stop as an approval or commit. A reboot also
				// invalidates the trial even if the OS interrupts this recovery.
				finish, done := context.WithTimeout(ctx, 3*time.Minute)
				err := g.sweep(finish, true)
				done()
				if err != nil {
					return true, 5
				}
				return false, 0
			}
		case <-tick.C:
		}
	}
}
