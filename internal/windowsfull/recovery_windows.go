package windowsfull

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

// PinRecoveryVault keeps the validated private directory in place while
// setup holds the operator's writer and wizard locks. It does not open any
// journal, credentials, identities or backups.
func (l *TrialLock) PinRecoveryVault(ctx context.Context, p TrialPaths, admin *windows.SID) error {
	if l == nil || !TrialDirectory(ctx, admin, p.Private, false) {
		return errTrial
	}
	if err := l.pin(ctx, p.Private, nil); err != nil {
		return err
	}
	if !TrialDirectory(ctx, admin, p.Private, false) {
		return errTrial
	}
	return ctx.Err()
}

// RecoverySlot selects one of two fixed siblings, always below the same
// Program Files directory as the verified Full. No configurable paths.
func (p TrialPaths) RecoverySlot(updated bool) TrialPaths {
	dir := "Tailnet Observer Recovery"
	if updated {
		dir += " v2"
	}
	p.Recovery = filepath.Join(filepath.Dir(p.FullDir), dir, "observer-migrate.exe")
	return p
}

func (p TrialPaths) UsesUpdatedRecovery() bool {
	return p.FullDir != "" && strings.EqualFold(p.Recovery, p.RecoverySlot(true).Recovery)
}

// QualitySlot is the signed predecessor. Never write a new guard over it.
func (p TrialPaths) QualitySlot() TrialPaths {
	p.Recovery = filepath.Join(filepath.Dir(p.FullDir), "Tailnet Observer Recovery v3", "observer-migrate.exe")
	return p
}

func (p TrialPaths) UsesQualityRecovery() bool {
	return p.FullDir != "" && strings.EqualFold(p.Recovery, p.QualitySlot().Recovery)
}

// PathSlot belongs to the previous private-path release. It can be
// authenticated as a predecessor but is never reused for a new trial.
func (p TrialPaths) PathSlot() TrialPaths {
	p.Recovery = filepath.Join(filepath.Dir(p.FullDir), "Tailnet Observer Recovery v4", "observer-migrate.exe")
	return p
}

func (p TrialPaths) UsesPathRecovery() bool {
	return p.FullDir != "" && strings.EqualFold(p.Recovery, p.PathSlot().Recovery)
}

// Release25dSlot holds the last release shared by 25d through 25g.
// It is only ever consulted as existing recovery evidence.
func (p TrialPaths) Release25dSlot() TrialPaths {
	p.Recovery = filepath.Join(filepath.Dir(p.FullDir), "Tailnet Observer Recovery v5", "observer-migrate.exe")
	return p
}
func (p TrialPaths) Uses25dRecovery() bool {
	return p.FullDir != "" && strings.EqualFold(p.Recovery, p.Release25dSlot().Recovery)
}

// CollectorSlot is the original 25h/25i operator. Its fixed 12 second
// readiness policy must not be inherited by a subsequent update.
func (p TrialPaths) CollectorSlot() TrialPaths {
	p.Recovery = filepath.Join(filepath.Dir(p.FullDir), "Tailnet Observer Recovery v6", "observer-migrate.exe")
	return p
}

func (p TrialPaths) UsesCollectorRecovery() bool {
	return p.FullDir != "" && strings.EqualFold(p.Recovery, p.CollectorSlot().Recovery)
}

// RefreshSlot survives an interruption between moving the previous Full
// out and putting its replacement in place. The signed core is still the
// 25h inventory. Only the operator is staged in a new directory.
func (p TrialPaths) RefreshSlot() TrialPaths {
	p.Recovery = filepath.Join(filepath.Dir(p.FullDir), "Tailnet Observer Recovery v7", "observer-migrate.exe")
	return p
}

func (p TrialPaths) UsesRefreshRecovery() bool {
	return p.FullDir != "" && strings.EqualFold(p.Recovery, p.RefreshSlot().Recovery)
}

func (p TrialPaths) QualityNext() string      { return p.FullDir + ".incoming-quality" }
func (p TrialPaths) QualityBackup() string    { return p.FullDir + ".prior-quality" }
func (p TrialPaths) PathNext() string         { return p.FullDir + ".incoming-path" }
func (p TrialPaths) PathBackup() string       { return p.FullDir + ".prior-path" }
func (p TrialPaths) Release25dNext() string   { return p.FullDir + ".incoming-25d" }
func (p TrialPaths) Release25dBackup() string { return p.FullDir + ".prior-25d" }
func (p TrialPaths) RefreshNext() string      { return p.FullDir + ".incoming-25h" }
func (p TrialPaths) RefreshBackup() string    { return p.FullDir + ".prior-25h" }

func RecoveryCommand(path string) string { return `"` + path + `" windows guard` }

// ReliableRecovery is shared by the signed operator and setup. A recovery
// service must run independently of the VPN it is charged with restoring.
func ReliableRecovery(config mgr.Config, actions []mgr.RecoveryAction, path string) bool {
	if config.StartType != windows.SERVICE_AUTO_START || config.DelayedAutoStart || config.ServiceType != windows.SERVICE_WIN32_OWN_PROCESS ||
		!strings.EqualFold(config.ServiceStartName, "LocalSystem") || !strings.EqualFold(config.BinaryPathName, RecoveryCommand(path)) || len(actions) == 0 || len(config.Dependencies) > 0 {
		return false
	}
	for _, action := range actions {
		if action.Type != mgr.ServiceRestart || action.Delay < 0 || action.Delay > 30*time.Second {
			return false
		}
	}
	return true
}
