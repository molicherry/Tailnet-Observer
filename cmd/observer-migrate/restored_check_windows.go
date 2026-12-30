//go:build windows && amd64 && observer_migration

package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

// The signed 25e operator can inspect the fixed 25d installation before it
// is selected for service. It takes no paths or identifiers. A detached
// check additionally requires the live original guard. Never use guard()
// (which causes a heartbeat write), commandLock or any mutating entry here.
func checkRestoredOnly(parent context.Context) (err error) {
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	if qualityManifest != windowsupdate.RestoredFull || recoveryRole != "" || !digest.MatchString(trialPublicKey) {
		return errTrialDenied
	}
	token := windows.GetCurrentProcessToken()
	access, err := adminAccess()
	if err != nil || !token.IsElevated() {
		return errTrialDenied
	}
	if member, err := windows.Token(0).IsMember(access.principal); err != nil || !member {
		return errTrialDenied
	}
	if service, err := svc.IsWindowsService(); err != nil || service {
		return errTrialDenied
	}
	user, err := token.GetTokenUser()
	if err != nil || user.User.Sid.IsWellKnown(windows.WinLocalSystemSid) {
		return errTrialDenied
	}
	key, err := hex.DecodeString(trialPublicKey)
	if err != nil || strings.Trim(trialPublicKey, "0") == "" {
		return errTrialDenied
	}
	p, err := windowsfull.LocalTrialPaths()
	if err != nil {
		return errTrialDenied
	}
	exe, err := os.Executable()
	if err != nil || !strings.EqualFold(filepath.Base(exe), "observer-migrate.exe") {
		return errTrialDenied
	}
	var pins, images windowsfull.TrialLock
	defer func() { err = errors.Join(err, pins.Close(), images.Close()) }()
	dir := filepath.Dir(exe)
	if pins.VerifyWizard(ctx, dir, key) != nil {
		return errKit
	}
	record, err := os.ReadFile(filepath.Join(dir, "BUILD.txt"))
	if err != nil || bytes.Count(record, []byte("\n"+windowsupdate.RestoredMark+"\n")) != 1 {
		return errKit
	}
	if _, _, err := images.VerifyPreservedTrial(ctx, p, key); err != nil || !images.ProtectedFull() {
		return errKit
	}
	h := nativeWindows{paths: p, key: key, vault: winVault{p.Private, access}, pins: &pins}
	if _, _, err := h.predecessorKit(ctx); err != nil {
		return err
	}
	if pins.PinRecoveryVault(ctx, p, access.principal) != nil {
		return errPrivate
	}
	for _, slot := range []windowsfull.TrialPaths{p.QualitySlot(), p.PathSlot(), p.Release25dSlot(), p.CollectorSlot(), p.RefreshSlot()} {
		if windowsfull.TrialLocation(ctx, filepath.Dir(slot.Recovery), true) != "missing" {
			return errKit
		}
	}
	if strings.EqualFold(exe, p.RecoverySlot(true).Recovery) {
		if !windowsfull.TrialDirectory(ctx, access.principal, dir, false) {
			return errKit
		}
	} else {
		if windowsfull.TrialLocation(ctx, filepath.Dir(p.RecoverySlot(true).Recovery), true) != "missing" {
			return errKit
		}
		instance, e := h.guardInstance(ctx)
		if e != nil || instance == "" {
			return errWinGuard
		}
		defer func() {
			if actual, e := h.guardInstance(ctx); e != nil || actual != instance {
				err = errWinGuard
			}
		}()
	}
	r, err := h.vault.load()
	if err != nil || r.Trial.Phase != restored {
		return errState
	}
	if pins.PinRestoredBackups(ctx, p, access.principal, r.Trial.ID) != nil ||
		!windowsfull.RestoredInventory(ctx, p.Private, r.Trial.ID) {
		return errBackup
	}
	m := winMachine{host: h, vault: h.vault, preserve: true}
	return m.verifyRestored(ctx, r)
}

func restoredFailure(err error) error {
	switch {
	case errors.Is(err, errKit):
		return windowsfull.RestoredKit
	case errors.Is(err, errWinGuard):
		return windowsfull.RestoredGuard
	case errors.Is(err, errState):
		return windowsfull.RestoredJournal
	case errors.Is(err, errBackup), errors.Is(err, errStore):
		return windowsfull.RestoredEvidence
	case errors.Is(err, errNative):
		return windowsfull.RestoredService
	case errors.Is(err, errIdentity):
		return windowsfull.RestoredIdentity
	case errors.Is(err, errPrivate):
		return windowsfull.RestoredPrivate
	default:
		return errTrialDenied
	}
}
