//go:build windows && amd64 && observer_migration

package main

import (
	"context"
	"errors"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
	"os"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// Fixed codes only. Never forward a service error, path, ID, local API
// response or command output to the desktop or diagnostic report.
func managedReason(err error) string {
	switch {
	case errors.Is(err, errRestore):
		return "recovery"
	case errors.Is(err, errWinFullSilent):
		return "silent"
	case errors.Is(err, errWinFullStarting):
		return "starting"
	case errors.Is(err, errWinStartupConflict):
		return "conflict"
	case errors.Is(err, errPending) && !errors.Is(err, errStarting):
		return "login"
	case errors.Is(err, errUnattended):
		return "unattended"
	case errors.Is(err, errRegistration):
		return "registration"
	case errors.Is(err, errSwitchBusy), errors.Is(err, errExclusive):
		return "busy"
	case errors.Is(err, errWinGuard):
		return "guard"
	case errors.Is(err, errBackup):
		return "backup"
	case errors.Is(err, errStore):
		return "store"
	case errors.Is(err, errPrivate):
		return "permissions"
	case errors.Is(err, errKit), errors.Is(err, errVersion):
		return "files"
	case errors.Is(err, errExpired):
		return "expired"
	case errors.Is(err, errIdentity), errors.Is(err, errPending):
		return "network"
	case errors.Is(err, errNative):
		return "service"
	default:
		return "record"
	}
}

func (h nativeWindows) managedAction(ctx context.Context, cmd command) error {
	if cmd.action == "managed-current" {
		kind := windowsfull.ManagedProduct()
		if kind == "" {
			return errRegistration
		}
		return h.managedEngine(kind).current(ctx, kind)
	}
	return h.managedLock(ctx, cmd.action, func(v winVault) error {
		r, pending, err := v.managedPending()
		if err != nil {
			return err
		}
		if pending {
			if cmd.action != "managed-recover" && (cmd.id != r.ID || (cmd.action != "managed-confirm" && cmd.action != "managed-rollback")) {
				return errSwitchBusy
			}
			return h.withRecordedOwner(ctx, r.Kind, func(e managedEngine) error {
				if cmd.action == "managed-confirm" {
					return e.keep(ctx, r)
				}
				return e.restoreManaged(ctx, r, true)
			})
		}
		if cmd.action != "managed-start" && cmd.action != "managed-check" {
			return errState
		}
		if !windowsfull.GuardAbsent(windowsfull.MaintenanceService) {
			return errWinGuard
		}
		k := windowsfull.ManagedProduct()
		return h.withRecordedOwner(ctx, k, func(e managedEngine) error {
			if cmd.action == "managed-check" {
				set, err := e.images(ctx)
				if err != nil || set[priorImage] != (refreshImage{}) || !set[stagedImage].valid() {
					return errKit
				}
				target := windowsupdate.Full
				if k == windowsfull.ManagedClean {
					target = windowsupdate.Clean
				}
				if set[stagedImage].Manifest != target {
					return errKit
				}
				_, err = e.baseline(ctx, k, set[liveImage])
				return err
			}
			trial, err := e.prepareManaged(ctx, k, cmd.id)
			if err != nil {
				return err
			}
			// No interruption until a second, verified process is actually
			// answering a fresh challenge on this boot. The lock excludes its
			// idle teardown until we have durably published or abandoned the trial.
			if err = h.managerWatchdog().createRecoveryService(ctx); err != nil {
				return errWinGuard
			}
			return e.beginManaged(ctx, trial)
		})
	})
}

type maintenanceGuard struct{ host nativeWindows }

// Remove only our own SCM registration, with the transaction lock held.
// Never alter the long-lived MSI or migration services.
func (g maintenanceGuard) retire(ctx context.Context) error {
	p := g.host.paths
	if !p.UsesMaintenance() {
		return errWinGuard
	}
	return withService(ctx, windowsfull.MaintenanceService, windows.DELETE, func(s *mgr.Service) error {
		c, e1 := s.Config()
		q, e2 := s.Query()
		a, e3 := s.RecoveryActions()
		if e1 != nil || e2 != nil || e3 != nil || q.ProcessId != uint32(os.Getpid()) || !windowsfull.ReliableRecovery(c, a, p.Recovery) || ctx.Err() != nil {
			return errWinGuard
		}
		return s.Delete()
	})
}

func (g maintenanceGuard) Execute(_ []string, requests <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	changes <- svc.Status{State: svc.StartPending, WaitHint: 20000}
	w := g.host.managerWatchdog()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if w.vault.access.directory(ctx, w.vault.dir, false) != nil || w.pulse(ctx) != nil {
		return true, 1
	}
	running := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	changes <- running
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		idle := false
		sweep := func(stop bool) error {
			work, finish := context.WithTimeout(ctx, 2*time.Minute)
			defer finish()
			return g.host.managedSweep(work, stop, func() error {
				if err := g.retire(work); err != nil {
					return err
				}
				idle = true
				return nil
			})
		}
		err := sweep(false)
		if idle && err == nil {
			return false, 0
		}
		// A busy operator owns the current transition. A durable failed
		// restore gets bounded retries, then waits for local recovery.
		if err != nil && !errors.Is(err, errExclusive) && !errors.Is(err, errRestore) {
			return true, 2
		}
		select {
		case req, ok := <-requests:
			if !ok {
				return true, 3
			}
			switch req.Cmd {
			case svc.Interrogate:
				if w.pulse(ctx) != nil {
					return true, 4
				}
				changes <- running
			case svc.Shutdown, svc.Stop:
				changes <- svc.Status{State: svc.StopPending, WaitHint: 150000}
				if err := sweep(true); err != nil {
					return true, 5
				}
				return false, 0
			}
		case <-tick.C:
		}
	}
}
