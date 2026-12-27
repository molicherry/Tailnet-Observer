package windowsfull

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"os"
	"path/filepath"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"golang.org/x/sys/windows"
)

const QualityMaintenanceManifest = "cbd42bc6c946a39d819abac9040e3d16df5a2c4de3912ae6c16611f5e459c4ea"
const ManagedQualityRecovery = "2ae0333c5465280157a510073be440778ab45559670493732ed85d2fae22a9f8"

func (p TrialPaths) UsesMaintenance() bool {
	return p.FullDir != "" && strings.EqualFold(p.Recovery, p.Maintenance().Recovery)
}

func (p TrialPaths) GuardName() string {
	if p.UsesMaintenance() {
		return MaintenanceService
	}
	return RecoveryService
}

func (l *TrialLock) VerifyMaintenance(ctx context.Context, dir string, key ed25519.PublicKey) error {
	if l.VerifyWizard(ctx, dir, key) != nil {
		return errTrial
	}
	data, e := os.ReadFile(filepath.Join(dir, "BUILD.txt"))
	if e != nil || bytes.Count(data, []byte("\n"+MaintenanceMark+"\n")) != 1 {
		return errTrial
	}
	return ctx.Err()
}

// QualityHistory locates the previous generation without inspecting account
// data. Only the independent operator may authenticate a sealed receipt.
type QualityHistory uint8

const (
	NoQualityUpdate QualityHistory = iota
	RetainedQuality
	ManagedQuality
)

func (p TrialPaths) QualityHistory(ctx context.Context, source string) (QualityHistory, error) {
	archive := TrialLocation(ctx, p.QualityBackup(), true)
	vault := p.QualityMaintenanceVault()
	pending := TrialLocation(ctx, filepath.Join(vault, MaintenancePending), false)
	committed := TrialLocation(ctx, filepath.Join(vault, QualityCommitted), false)
	incoming := TrialLocation(ctx, p.QualityNext(), true)
	if incoming != "missing" || pending != "missing" {
		return 0, errTrial
	}
	return classifyQuality(source, archive, committed)
}

func classifyQuality(source, archive, committed string) (QualityHistory, error) {
	if archive == "missing" && committed == "missing" {
		return NoQualityUpdate, nil
	}
	if archive != "present" || (source != ManagedQualityFull && source != CleanQuality) {
		return 0, errTrial
	}
	if committed == "present" {
		return ManagedQuality, nil
	}
	if committed == "missing" && source == ManagedQualityFull {
		return RetainedQuality, nil
	}
	return 0, errTrial
}

// VerifyBaseRecovery authenticates both parts of an earlier signed release,
// including any side-by-side revision, without changing the active service.
func (l *TrialLock) VerifyBaseRecovery(ctx context.Context, p TrialPaths, full string, key ed25519.PublicKey) error {
	history, err := p.QualityHistory(ctx, full)
	if err != nil || p.UsesQualityRecovery() && history != RetainedQuality {
		return errTrial
	}
	if history != NoQualityUpdate {
		// The original service must still match the older archived Full.
		// Verify that archive under its own read pins as well as its manifest.
		var archive TrialLock
		old := p
		old.FullDir = p.QualityBackup()
		_, _, e := archive.VerifyPreservedTrial(ctx, old, key)
		full = ManifestDigest(ctx, old.FullDir)
		safe := e == nil && archive.ProtectedFull() && release.PreQualitySource(full)
		if archive.Close() != nil || !safe {
			return errTrial
		}
		if history == RetainedQuality {
			v3 := filepath.Dir(p.QualitySlot().Recovery)
			if (!p.UsesQualityRecovery() && !p.UsesRefreshRecovery()) ||
				l.VerifyWizard(ctx, v3, key) != nil || ManifestDigest(ctx, v3) != ManagedQualityRecovery {
				return errTrial
			}
		}
	}
	dir := filepath.Dir(p.RecoverySlot(false).Recovery)
	id := ManifestDigest(ctx, dir)
	switch {
	case full == ManagedQualityFull && id == ManagedQualityRecovery:
		if l.VerifyWizard(ctx, dir, key) != nil {
			return errTrial
		}
	case full == release.RevisionFullManifest && id == release.RevisionRecoveryManifest:
		if l.VerifyWizard(ctx, dir, key) != nil {
			return errTrial
		}
	case release.ApprovedWindowsPair(full, id):
		if l.VerifyPreviousWizard(ctx, dir, key) != nil && l.VerifyStableWizard(ctx, dir, key) != nil {
			return errTrial
		}
	default:
		return errTrial
	}
	if ManifestDigest(ctx, dir) != id {
		return errTrial
	}
	if p.UsesUpdatedRecovery() {
		v2 := filepath.Dir(p.Recovery)
		if full == release.RevisionFullManifest || full == ManagedQualityFull || l.VerifyWizard(ctx, v2, key) != nil || ManifestDigest(ctx, v2) != release.RevisionRecoveryManifest {
			return errTrial
		}
	}
	return ctx.Err()
}

func GuardAbsent(name string) (absent bool) {
	if name != RecoveryService && name != MaintenanceService {
		return false
	}
	m, e := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if e != nil {
		return false
	}
	defer func() {
		if windows.CloseServiceHandle(m) != nil {
			absent = false
		}
	}()
	n, e := windows.UTF16PtrFromString(name)
	if e != nil {
		return false
	}
	h, e := windows.OpenService(m, n, windows.SERVICE_QUERY_STATUS)
	if e == nil {
		if windows.CloseServiceHandle(h) != nil {
			return false
		}
		return false
	}
	return e == windows.ERROR_SERVICE_DOES_NOT_EXIST
}
