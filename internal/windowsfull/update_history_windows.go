package windowsfull

import (
	"context"
	"crypto/ed25519"
	"errors"
	"path/filepath"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

// A PastUpdate describes a single immutable predecessor. Callers obtain the
// archive names here, never from the content of a saved transaction.
type PastUpdate struct {
	Old, Next, Backup                            string
	Managed                                      bool
	Vault, Operator, Committed, OperatorManifest string
}

type previousSlot struct {
	backup, incoming, vault, operator, committed, operatorManifest string
	full, clean                                                    string
}

// PinRecordedGuard authenticates the selected service when the new
// operator already has a sealed owner record. The caller additionally
// compares the exact slot and manifest against that protected record.
func (l *TrialLock) PinRecordedGuard(ctx context.Context, p TrialPaths, key ed25519.PublicKey) error {
	if p.FullDir == "" || (p != p.RecoverySlot(false) && p != p.RecoverySlot(true) && p != p.QualitySlot() && p != p.PathSlot() && p != p.Release25dSlot()) {
		return errTrial
	}
	dir := filepath.Dir(p.Recovery)
	id := ManifestDigest(ctx, dir)
	switch {
	case p.UsesUpdatedRecovery() && id != release.RevisionRecoveryManifest && !release.Updated25d(id),
		p.Uses25dRecovery() && !release.Recovery25d(id),
		p.UsesQualityRecovery() && id != ManagedQualityRecovery,
		p.UsesPathRecovery() && id != release.ManagedPathRecovery:
		return errTrial
	case id == release.ManagedPathRecovery || id == ManagedQualityRecovery || id == release.RevisionRecoveryManifest || release.Recovery25d(id):
		if l.VerifyWizard(ctx, dir, key) != nil {
			return errTrial
		}
	case p == p.RecoverySlot(false):
		if l.VerifyPreviousWizard(ctx, dir, key) != nil && l.VerifyStableWizard(ctx, dir, key) != nil {
			return errTrial
		}
	default:
		return errTrial
	}
	if id == "" || ManifestDigest(ctx, dir) != id {
		return errTrial
	}
	return ctx.Err()
}

// Only the independent operator can authenticate the receipts themselves.
type historyKind uint8

const (
	noHistory historyKind = iota
	retainedHistory
	managedHistory
)

func (s previousSlot) history(ctx context.Context, source string) (historyKind, error) {
	if err := ctx.Err(); err != nil {
		return noHistory, err
	}
	if TrialLocation(ctx, s.incoming, true) != "missing" ||
		TrialLocation(ctx, filepath.Join(s.vault, MaintenancePending), false) != "missing" {
		return noHistory, errTrial
	}
	archive := TrialLocation(ctx, s.backup, true)
	committed := TrialLocation(ctx, filepath.Join(s.vault, s.committed), false)
	return s.classify(source, archive, committed)
}

func (s previousSlot) classify(source, archive, committed string) (historyKind, error) {
	if archive == "missing" && committed == "missing" {
		return noHistory, nil
	}
	if archive != "present" || source == "" || (source != s.full && source != s.clean) {
		return noHistory, errTrial
	}
	if committed == "present" {
		return managedHistory, nil
	}
	if committed == "missing" && source == s.full {
		return retainedHistory, nil
	}
	return noHistory, errTrial
}

// HistoricalGenerations bounds the archived directories and retained
// receipts considered at preflight. There can be at most one per slot.
const HistoricalGenerations = 3

func (p TrialPaths) previousSlots() [HistoricalGenerations]previousSlot {
	return [HistoricalGenerations]previousSlot{
		{
			backup: p.Release25dBackup(), incoming: p.Release25dNext(), vault: p.Release25dMaintenanceVault(),
			operator: filepath.Dir(p.Release25dMaintenance().Recovery), committed: Release25dCommitted,
			operatorManifest: Release25dMaintenanceManifest, full: release.Managed25dFull, clean: Clean25d,
		},
		{
			backup: p.PathBackup(), incoming: p.PathNext(), vault: p.PathMaintenanceVault(),
			operator: filepath.Dir(p.PathMaintenance().Recovery), committed: PathCommitted,
			operatorManifest: PathMaintenanceManifest, full: ManagedPathFull, clean: CleanPath,
		},
		{
			backup: p.QualityBackup(), incoming: p.QualityNext(), vault: p.QualityMaintenanceVault(),
			operator: filepath.Dir(p.QualityMaintenance().Recovery), committed: QualityCommitted,
			operatorManifest: QualityMaintenanceManifest, full: ManagedQualityFull, clean: CleanQuality,
		},
	}
}

// PreviousUpdates walks toward the original installation. inspect must check
// the complete, pinned archive before returning its manifest or inventory.
// A direct install has no predecessor. Missing, mismatched or out-of-order
// evidence fails closed, including a staging directory from an older attempt.
func (p TrialPaths) PreviousUpdates(ctx context.Context, source string, inspect func(context.Context, string) (string, error)) ([]PastUpdate, error) {
	if p.FullDir == "" || p.Private == "" || inspect == nil || (!release.RefreshSource(source) && !CleanSource(source)) {
		return nil, errTrial
	}
	var steps []PastUpdate
	for _, slot := range p.previousSlots() {
		kind, err := slot.history(ctx, source)
		if err != nil {
			return nil, err
		}
		if kind == noHistory {
			continue
		}
		managed := kind == managedHistory
		if managed && len(steps) > 0 && !steps[len(steps)-1].Managed {
			return nil, errTrial
		}
		older, err := inspect(ctx, slot.backup)
		if err != nil {
			return nil, err
		}
		if !release.EarlierFull(older, source) && !EarlierClean(older, source) {
			return nil, errTrial
		}
		steps = append(steps, PastUpdate{
			Old: older, Next: source, Backup: slot.backup, Managed: managed,
			Vault: slot.vault, Operator: slot.operator, Committed: slot.committed,
			OperatorManifest: slot.operatorManifest,
		})
		source = older
	}
	return steps, ctx.Err()
}

// VerifyPastClean rejects any unrelated MSI directory, even when its numeric
// product version matches. The independent operator authenticates receipts.
func (p TrialPaths) VerifyPastClean(ctx context.Context, source string) error {
	if !CleanSource(source) {
		return errTrial
	}
	_, err := p.PreviousUpdates(ctx, source, func(ctx context.Context, path string) (id string, err error) {
		prior := p
		prior.FullDir = path
		var lock TrialLock
		defer func() { err = errors.Join(err, lock.Close()) }()
		// VerifyClean pins the MSI file set and checks its ACLs itself.
		// ProtectedFull is for the different, signed migration inventory.
		id, _, _, err = lock.VerifyClean(ctx, prior, "")
		return id, err
	})
	return err
}

func (p TrialPaths) previousFull(ctx context.Context, source string, key ed25519.PublicKey) ([]PastUpdate, error) {
	if !release.RefreshSource(source) {
		return nil, errTrial
	}
	return p.PreviousUpdates(ctx, source, func(ctx context.Context, path string) (id string, err error) {
		old := p
		old.FullDir = path
		var lock TrialLock
		defer func() { err = errors.Join(err, lock.Close()) }()
		if _, _, e := lock.VerifyPreservedTrial(ctx, old, key); e != nil || !lock.ProtectedFull() {
			return "", errTrial
		}
		return ManifestDigest(ctx, path), ctx.Err()
	})
}

// A service which was retained through a prior switch must still refer to
// that exact slot, or the newly staged operator while it verifies preflight.
func (p TrialPaths) supportsHistory(steps []PastUpdate) bool {
	for _, step := range steps {
		if step.Managed {
			continue
		}
		if p.UsesCollectorRecovery() || p.UsesRefreshRecovery() {
			return true
		}
		return (step.Next == release.Managed25dFull && p.Uses25dRecovery()) ||
			(step.Next == ManagedPathFull && p.UsesPathRecovery()) ||
			(step.Next == ManagedQualityFull && p.UsesQualityRecovery())
	}
	return !p.Uses25dRecovery() && !p.UsesPathRecovery() && !p.UsesQualityRecovery()
}

func (l *TrialLock) pinHistoricalGuards(ctx context.Context, p TrialPaths, steps []PastUpdate, key ed25519.PublicKey) error {
	if !p.supportsHistory(steps) {
		return errTrial
	}
	for _, step := range steps {
		if step.Managed {
			continue
		}
		var path, want string
		switch step.Next {
		case release.Managed25dFull:
			path = p.Release25dSlot().Recovery
			want = ManifestDigest(ctx, filepath.Dir(path))
			if !release.Recovery25d(want) {
				return errTrial
			}
		case ManagedPathFull:
			path, want = p.PathSlot().Recovery, release.ManagedPathRecovery
		case ManagedQualityFull:
			path, want = p.QualitySlot().Recovery, ManagedQualityRecovery
		default:
			return errTrial
		}
		dir := filepath.Dir(path)
		if l.VerifyWizard(ctx, dir, key) != nil || ManifestDigest(ctx, dir) != want {
			return errTrial
		}
	}
	return ctx.Err()
}
