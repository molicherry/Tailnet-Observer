//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/migrationcheck"
	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull/trialapi"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc/mgr"
)

// Memory only. Never format these values or export them from the launcher.
type ownershipEvidence struct {
	run    recordedRun
	host   desktopHost
	owner  windowsfull.Installation
	image  string
	sample localSample
	guard  guardState
}

func usableNetwork(a localSample, now time.Time) bool {
	return a.stateErr == nil && a.prefsErr == nil && a.adapterErr == nil &&
		a.state.Version != "" && migrationcheck.CheckStatus(a.state, now) == 0 &&
		migrationcheck.CheckPreferences(a.prefs) == 0 && a.prefs.ForceDaemon && !a.prefs.RunSSH &&
		migrationcheck.CheckAddresses(a.state.TailscaleIPs, a.kernel) == 0
}

func networkPreserved(a, b localSample, now time.Time) bool {
	if !usableNetwork(a, now) || !usableNetwork(b, now) || !samePeer(a.state, b.state) || !samePolicy(a.prefs, b.prefs) ||
		a.state.CurrentTailnet.MagicDNSEnabled != b.state.CurrentTailnet.MagicDNSEnabled ||
		a.state.Version != b.state.Version || a.prefs.ControlURL != b.prefs.ControlURL {
		return false
	}
	lhs, ok := windowsAddresses(a.state.TailscaleIPs)
	rhs, also := windowsAddresses(b.state.TailscaleIPs)
	return ok && also && slices.Equal(lhs, rhs)
}

func (p ownershipEvidence) unchanged(other ownershipEvidence) bool {
	return p.host == other.host && p.run == other.run && p.guard == other.guard && p.owner == other.owner && p.image == other.image &&
		networkPreserved(p.sample, other.sample, time.Now())
}

func fullSample(parent context.Context, p windowsfull.TrialPaths) (windowsfull.Installation, localSample, error) {
	ctx, cancel := context.WithTimeout(parent, 9*time.Second)
	defer cancel()
	owner, e := p.RunningFullOwner(ctx)
	if e != nil {
		return windowsfull.Installation{}, localSample{}, errIdentity
	}
	rt := trialapi.Transport(owner, errIdentity)
	defer rt.CloseIdleConnections()
	a := sampleOriginal(ctx, rt, readAdapter)
	b := sampleOriginal(ctx, rt, readAdapter)
	if a.prefsErr == nil && b.prefsErr == nil && !a.prefs.ForceDaemon && !b.prefs.ForceDaemon {
		return windowsfull.Installation{}, localSample{}, errors.Join(errIdentity, managedLoginCheck)
	}
	after, e := p.RunningFullOwner(ctx)
	if e != nil || ctx.Err() != nil || owner != after || !networkPreserved(a, b, time.Now()) {
		return windowsfull.Installation{}, localSample{}, errIdentity
	}
	return owner, b, nil
}

func proofFiles(ctx context.Context, p windowsfull.TrialPaths, run recordedRun) bool {
	product, _ := release.WindowsStockProduct(run.version)
	if run.phase != "committed" || product == "" || !backupName.MatchString(run.id+".handoff") {
		return false
	}
	for _, suffix := range []string{"-before.bin", "-stopped.bin", ".handoff"} {
		if windowsfull.TrialLocation(ctx, filepath.Join(p.Private, run.id+suffix), false) != "present" {
			return false
		}
	}
	return windowsfull.TrialLocation(ctx, filepath.Join(p.Private, run.id+".closed"), false) == "missing"
}

func confirmedGuardian(ctx context.Context, p windowsfull.TrialPaths) (guardState, error) {
	var guard guardState
	err := withGuard(ctx, false, func(service *mgr.Service) error {
		var e error
		guard, e = (nativeGuard{p: p, service: service}).snapshot(ctx)
		return e
	})
	if err != nil || !guard.ready(p.UsesUpdatedRecovery() || p.UsesQualityRecovery() || p.UsesPathRecovery() || p.Uses25dRecovery() || p.UsesCollectorRecovery() || p.UsesRefreshRecovery()) {
		return guardState{}, errHandoff
	}
	return guard, nil
}

func (k Keys) ownershipProof(parent context.Context, payload fs.FS, h desktopHost, lock *windowsfull.TrialLock) (out ownershipEvidence, err error) {
	return k.proveInstallation(parent, payload, h, lock, false)
}

// A residual EXE can only be revisited on a separately authenticated
// independent host. It cannot stand in for evidence of a fresh conversion.
func (k Keys) proveInstallation(parent context.Context, payload fs.FS, h desktopHost, lock *windowsfull.TrialLock, residual bool) (out ownershipEvidence, err error) {
	ctx, cancel := context.WithTimeout(parent, 50*time.Second)
	defer cancel()
	if !h.migrated || h.independent != residual || !k.Valid() || k.Migration == "" || k.Installer == "" || !hasOwnershipMSI(payload) {
		return out, errPair
	}
	actual, err := k.desktopHost(ctx, payload, lock)
	if err != nil || actual != h {
		return out, errHandoff
	}
	p := h.paths
	admin, e := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if e != nil || lock.PinRecoveryVault(ctx, p, admin) != nil {
		return out, errHandoff
	}
	out.host = h
	out.run = readRecordedRun(ctx, p)
	if !proofFiles(ctx, p, out.run) || lock.PinCommittedBackups(ctx, p, admin, out.run.id) != nil ||
		readRecordedRun(ctx, p) != out.run {
		return out, errHandoff
	}
	if _, out.image, err = lock.VerifyPreservedTrial(ctx, p, public(k.Migration)); err != nil {
		return out, errPair
	}
	if out.guard, err = confirmedGuardian(ctx, p); err != nil {
		return out, err
	}
	if residual {
		if out.run.version != release.WindowsStock1047Version || !ownerRegistered(ctx, p) || !p.StockFilesAbsent(ctx, out.run.version) ||
			!absentReg(uninstallRoot+release.WindowsStock1047Product, registry.WOW64_64KEY) {
			return out, errProduct
		}
		if err = verifyResidualBundle(ctx); err != nil {
			return out, err
		}
	} else if err = stockRegistered(ctx, p, out.run.version); err != nil {
		return out, err
	}
	if err = stockClientIdle(ctx, p); err != nil {
		return out, err
	}
	if out.owner, out.sample, err = fullSample(ctx, p); err != nil {
		return out, err
	}
	return out, out.checkStore(ctx)
}

func (p ownershipEvidence) checkStore(ctx context.Context) error {
	admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil || p.sample.state.Self == nil || p.host.paths.CheckLiveHandoff(ctx, admin, p.run.id, p.image, p.sample.state.Self.ID) != nil {
		return errHandoff
	}
	return ctx.Err()
}

// The official MSI has its own close action. Do not let it close GUIs
// belonging to other users or an ambiguous same-name application.
func stockClientIdle(ctx context.Context, p windowsfull.TrialPaths) error {
	_, process, e := matchingClient(ctx, filepath.Join(filepath.Dir(p.Original), "tailscale-ipn.exe"), true)
	if e != nil {
		return errOwnerBusy
	}
	if process != 0 && windows.CloseHandle(process) != nil {
		return errOwnerBusy
	}
	return ctx.Err()
}

func (k Keys) reviewOwnership(ctx context.Context, payload fs.FS, h desktopHost) (proof ownershipEvidence, err error) {
	var lock windowsfull.TrialLock
	defer func() { err = errors.Join(err, lock.Close()) }()
	if windowsfull.TrialLocation(ctx, ownershipStage(h.paths), true) != "missing" {
		return proof, errOwnerStage
	}
	return k.ownershipProof(ctx, payload, h, &lock)
}
