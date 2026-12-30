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

// VerifyBaseRecovery authenticates both parts of an earlier signed release,
// including any side-by-side revision, without changing the active service.
func (l *TrialLock) VerifyBaseRecovery(ctx context.Context, p TrialPaths, full string, key ed25519.PublicKey) error {
	steps, err := p.previousFull(ctx, full, key)
	if err != nil || l.pinHistoricalGuards(ctx, p, steps, key) != nil {
		return errTrial
	}
	if len(steps) > 0 {
		full = steps[len(steps)-1].Old
	}
	dir := filepath.Dir(p.RecoverySlot(false).Recovery)
	id := ManifestDigest(ctx, dir)
	switch {
	case full == release.Managed25dFull && release.Recovery25d(id):
		if l.VerifyWizard(ctx, dir, key) != nil {
			return errTrial
		}
	case full == ManagedPathFull && id == release.ManagedPathRecovery:
		if l.VerifyWizard(ctx, dir, key) != nil {
			return errTrial
		}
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
		updated := ManifestDigest(ctx, v2)
		if !verifiedSupplement(full, id, updated) || l.VerifyWizard(ctx, v2, key) != nil || ManifestDigest(ctx, v2) != updated {
			return errTrial
		}
	}
	return ctx.Err()
}

// The 25d restored transaction exception never authorizes mixing an
// older original pair and a newer recovery binary across product families.
func verifiedSupplement(full, base, next string) bool {
	return release.ApprovedWindowsPair(full, base) && next == release.RevisionRecoveryManifest ||
		full == release.Managed25dFull && base == release.Managed25dRecovery && release.Updated25d(next)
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
