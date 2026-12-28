package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
)

// Only the exact approved 25d pair can supply a restored predecessor. Verify
// both signatures even when setup has already authenticated them.
func (h nativeWindows) predecessorKit(ctx context.Context) (string, string, error) {
	dir := filepath.Dir(h.paths.RecoverySlot(false).Recovery)
	if h.pins == nil || qualityManifest != windowsupdate.RestoredFull ||
		!windowsfull.TrialDirectory(ctx, h.vault.access.principal, dir, false) ||
		h.pins.VerifyWizard(ctx, dir, h.key) != nil || windowsfull.ManifestDigest(ctx, dir) != windowsupdate.RestoredRecovery {
		return "", "", errKit
	}
	kit, daemon, err := h.pins.VerifyPreservedTrial(ctx, h.paths, h.key)
	if err != nil || windowsfull.ManifestDigest(ctx, h.paths.FullDir) != windowsupdate.RestoredFull {
		return "", "", errKit
	}
	return kit, daemon, ctx.Err()
}

func (h nativeWindows) restoredSlot(ctx context.Context) bool {
	return h.paths.UsesUpdatedRecovery() &&
		windowsfull.ManifestDigest(ctx, filepath.Dir(h.paths.RecoverySlot(false).Recovery)) == windowsupdate.RestoredRecovery
}

// A retired receipt binds the backups, original identity and candidate.
// After restoration the original can legitimately rotate its live state. The
// last two slots refer to the retired writer, not to the current live file.
func (m *winMachine) verifyRestored(ctx context.Context, r winRecord) error {
	t := r.Trial
	if ctx.Err() != nil || !r.valid() || t.Schema != preserveSchema || t.Phase != restored ||
		t.Stopped == "" || !m.preserve || m.vault.onlyHandoff("") != nil {
		return errState
	}
	u, err := m.checked(ctx, t)
	if err != nil || u.full || !u.running || u.automatic != t.Original.Enabled {
		return errNative
	}
	kit, daemon, err := m.host.kit(ctx, true)
	if err != nil || kit != r.Kit || daemon != t.Original.Daemon {
		return errKit
	}
	before, err := m.backupData(t, false)
	defer clear(before)
	if err != nil {
		return errBackup
	}
	stopped, err := m.backupData(t, true)
	defer clear(stopped)
	kind := windowsEnvelope(stopped, true)
	if err != nil || kind == "" || kind != windowsEnvelope(before, true) {
		return errBackup
	}
	receipt, err := m.vault.read(t.ID+".closed", receiptSize)
	defer clear(receipt)
	if err != nil || len(receipt) != receiptSize || !bytes.Equal(receipt[:receiptHead], receiptHeader(t, kind)) {
		return errStore
	}
	current, err := m.state(ctx)
	defer clear(current)
	if err != nil || windowsEnvelope(current, true) != kind {
		return errStore
	}
	id, version, err := m.observe(ctx, u, nil)
	if err != nil || version != t.Original.Version || id != t.Original.Identity {
		return errIdentity
	}
	if live, err := m.checked(ctx, t); err != nil || live != u || m.vault.onlyHandoff("") != nil {
		return errNative
	}
	if after, err := m.vault.load(); err != nil || after != r {
		return errState
	}
	return ctx.Err()
}

// Only a separately confirmed begin may supersede trial.record. Preserve the
// original DPAPI ciphertext under a create-only name. A retry after a crash
// may reuse the exact same bytes, never a different file at that name.
func (d winVault) archiveRestored(ctx context.Context, r winRecord) error {
	if ctx.Err() != nil || !r.valid() || r.Trial.Phase != restored || r.Trial.Schema != preserveSchema {
		return errInvalid
	}
	const limit = 8192 + 16384
	data, err := d.read(winJournal, limit)
	defer clear(data)
	if err != nil {
		return errPrivate
	}
	plain, err := protectWin(data, winJournal, false)
	defer clear(plain)
	if err != nil || !matchesRecord(plain, r) || ctx.Err() != nil {
		return errPrivate
	}
	name := r.Trial.ID + ".restored"
	prior, err := d.read(name, limit)
	defer clear(prior)
	if errors.Is(err, os.ErrNotExist) {
		if d.write(name, data, false) != nil {
			return errPrivate
		}
		prior, err = d.read(name, limit)
		defer clear(prior)
	}
	if err != nil || !bytes.Equal(data, prior) {
		return errPrivate
	}
	return ctx.Err()
}
