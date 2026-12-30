//go:build windows && amd64

package main

import (
	"context"
	"errors"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
	"path/filepath"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows/svc/mgr"
)

type cleanDisk struct{ nativeWindows }

func (d cleanDisk) verifyClean(ctx context.Context, s refreshSlot, l *windowsfull.TrialLock) (refreshImage, error) {
	p := d.paths
	p.FullDir = d.slot(s)
	if p.FullDir == "" || ctx.Err() != nil {
		return refreshImage{}, errKit
	}
	if windowsfull.TrialLocation(ctx, p.FullDir, true) == "missing" {
		return refreshImage{}, nil
	}
	id, kit, daemon, err := l.VerifyClean(ctx, p, windowsupdate.Clean)
	if err != nil {
		return refreshImage{}, errKit
	}
	return refreshImage{id, kit, daemon}, ctx.Err()
}
func (d cleanDisk) inspect(ctx context.Context, s refreshSlot) (refreshImage, error) {
	var l windowsfull.TrialLock
	i, err := d.verifyClean(ctx, s, &l)
	return i, errors.Join(err, l.Close())
}
func (d cleanDisk) pin(ctx context.Context, expected refreshImage) (func() error, error) {
	var l windowsfull.TrialLock
	i, err := d.verifyClean(ctx, liveImage, &l)
	if err != nil || i != expected || !i.valid() {
		return nil, errors.Join(errKit, l.Close())
	}
	return l.Close, nil
}

// Read the *configured* earlier service. An abandoned v2/v3 staging
// directory alone is never an authority for the owner of the old record.
func (h nativeWindows) originalGuard(ctx context.Context, old refreshImage, expected string) (stamp string, err error) {
	p := h.paths.RecoverySlot(false)
	err = withService(ctx, windowsfull.RecoveryService, 0, func(s *mgr.Service) error {
		c, e := s.Config()
		if e != nil {
			return errWinGuard
		}
		for _, choice := range []windowsfull.TrialPaths{p, p.RecoverySlot(true), p.QualitySlot(), p.PathSlot(), p.Release25dSlot()} {
			if strings.EqualFold(c.BinaryPathName, windowsfull.RecoveryCommand(choice.Recovery)) {
				p = choice
				return nil
			}
		}
		return errWinGuard
	})
	if err != nil {
		return "", errWinGuard
	}
	h.paths = p
	var pins windowsfull.TrialLock
	defer func() { err = errors.Join(err, pins.Close()) }()
	if expected == "" {
		if pins.VerifyBaseRecovery(ctx, p, old.Manifest, h.key) != nil {
			return "", errKit
		}
		if h.vault.access.directory(ctx, filepath.Dir(p.RecoverySlot(false).Recovery), false) != nil {
			return "", errPrivate
		}
	} else if !digest.MatchString(expected) || pins.PinRecordedGuard(ctx, p, h.key) != nil {
		return "", errKit
	}
	for _, path := range []string{filepath.Dir(p.Recovery), p.Private} {
		if h.vault.access.directory(ctx, path, false) != nil {
			return "", errPrivate
		}
	}
	id := windowsfull.ManifestDigest(ctx, filepath.Dir(p.Recovery))
	if !digest.MatchString(id) {
		return "", errKit
	}
	stamp = hash([]byte("owner-guard-v1\x00" + p.Recovery + "\x00" + id))
	if expected != "" && stamp != expected {
		return "", errWinGuard
	}
	if _, e := h.guardInstance(ctx); e != nil {
		return "", errWinGuard
	}
	return stamp, ctx.Err()
}
func (h nativeWindows) managedRegistration(ctx context.Context, k windowsfull.ManagedKind, old refreshImage, gap bool, expected string) (string, error) {
	p := h.paths
	if !windowsfull.ManagedRegistration(ctx, p, k, gap) || windowsfull.TrialLocation(ctx, filepath.Join(filepath.Dir(p.FullDir), release.WindowsOwnerStage), true) != "missing" {
		return "", errRegistration
	}
	if k == windowsfull.ManagedClean {
		for _, d := range []string{filepath.Dir(p.RecoverySlot(false).Recovery), filepath.Dir(p.RecoverySlot(true).Recovery), filepath.Dir(p.QualitySlot().Recovery), filepath.Dir(p.PathSlot().Recovery), filepath.Dir(p.Release25dSlot().Recovery), filepath.Dir(p.CollectorSlot().Recovery), filepath.Dir(p.RefreshSlot().Recovery), p.Private} {
			if windowsfull.TrialLocation(ctx, d, true) != "missing" {
				return "", errRegistration
			}
		}
		if !windowsfull.GuardAbsent(windowsfull.RecoveryService) {
			return "", errWinGuard
		}
		if expected != "" {
			return "", errRegistration
		}
		return "", ctx.Err()
	}
	if k != windowsfull.ManagedOwner || windowsfull.TrialLocation(ctx, filepath.Join(p.Private, refreshJournal), false) != "missing" {
		return "", errRegistration
	}
	return h.originalGuard(ctx, old, expected)
}

func (h nativeWindows) managerWatchdog() nativeWindows {
	h.paths = h.paths.Maintenance()
	h.vault.dir = h.paths.MaintenanceVault()
	return h
}

func (h nativeWindows) managedEngine(kind windowsfull.ManagedKind) managedEngine {
	var disk refreshDisk = h
	if kind == windowsfull.ManagedClean {
		disk = cleanDisk{h}
	}
	watch := h.managerWatchdog()
	m := &winMachine{host: h, vault: h.vault, preserve: true}
	return managedEngine{
		refreshEngine: refreshEngine{m: m, disk: disk, target: windowsupdate.Full},
		private:       watch.vault, registration: h.managedRegistration, guard: watch.guard,
	}
}

// Serialize against both the temporary recovery loop and the original
// handoff writer. No lock spans a user prompt.
func (h nativeWindows) managedLock(ctx context.Context, op string, run func(winVault) error) (err error) {
	private := h.managerWatchdog().vault
	if err = private.access.directory(ctx, private.dir, op == "managed-check" || op == "managed-start"); err != nil {
		return err
	}
	action := "verify"
	if op == "watch" {
		action = "watch"
	}
	lock, err := private.commandLock(ctx, action)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	return run(private)
}

func (h nativeWindows) withRecordedOwner(ctx context.Context, k windowsfull.ManagedKind, run func(managedEngine) error) (err error) {
	if k == windowsfull.ManagedOwner {
		lock, e := h.vault.commandLock(ctx, "verify")
		if e != nil {
			return e
		}
		defer func() { err = errors.Join(err, lock.Close()) }()
	} else if k != windowsfull.ManagedClean {
		return errRegistration
	}
	return run(h.managedEngine(k))
}

func (h nativeWindows) managedSweep(ctx context.Context, stopping bool, onIdle func() error) error {
	return h.managedLock(ctx, "watch", func(v winVault) error {
		r, ok, err := v.managedPending()
		if err != nil {
			return err
		}
		if !ok {
			return onIdle()
		}
		if r.Retries >= maxAttempts {
			return errRestore
		}
		return h.withRecordedOwner(ctx, r.Kind, func(e managedEngine) error {
			if !stopping {
				if _, readyErr := e.ready(ctx, r); readyErr == nil {
					return nil
				}
				// On reboot the SCM starts unrelated services in parallel.
				// Give the original guard and the VPN supervisor time to reach
				// stable states before spending a bounded rollback attempt.
				if now, clockErr := e.m.now(); clockErr == nil && now.Boot != r.Start.Boot && r.Retries == 0 {
					e.waitAfterBoot(ctx, r)
				}
			}
			if err := e.restoreManaged(ctx, r, false); err != nil {
				return err
			}
			return onIdle()
		})
	})
}

func (e managedEngine) waitAfterBoot(parent context.Context, r managedRecord) {
	ctx, cancel := context.WithTimeout(parent, 35*time.Second)
	defer cancel()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		if _, err := e.service(ctx, r.Layout); err == nil {
			if _, err = e.authenticate(ctx, r); err == nil {
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
