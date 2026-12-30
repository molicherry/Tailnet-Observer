//go:build windows && amd64

package windowsfull

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

// Each digit, newest first, represents an absent, retained-original or
// independent upgrade. Conversion to independent is possible only once.
func TestCollectorUpgradeHistory(t *testing.T) {
	for _, kind := range []string{"migrated", "clean"} {
		for n := 0; n < 27; n++ {
			digits := [3]byte{}
			x := n
			for i := range digits {
				digits[i] = "-RM"[x%3]
				x /= 3
			}
			t.Run(kind+"/"+string(digits[:]), func(t *testing.T) {
				p := historyTree(t)
				slots := p.previousSlots()
				if slots[0].backup != p.Release25dBackup() || slots[1].backup != p.PathBackup() || slots[2].backup != p.QualityBackup() {
					t.Fatal("wrong historical ordering")
				}
				oldest := release.RevisionFullManifest
				ids := [3]string{release.Managed25dFull, ManagedPathFull, ManagedQualityFull}
				if kind == "clean" {
					oldest = CleanDesktop
					ids = [3]string{Clean25d, CleanPath, CleanQuality}
				}
				data := map[string]string{}
				latestRetained := -1
				valid := true
				for i, digit := range digits {
					if digit == '-' {
						continue
					}
					stageHistory(t, p, i, digit == 'M')
					if digit == 'R' {
						if kind == "clean" {
							valid = false
						}
						if latestRetained < 0 {
							latestRetained = i
						}
					} else if latestRetained >= 0 {
						valid = false
					}
				}
				source := oldest
				for i := len(digits) - 1; i >= 0; i-- {
					if digits[i] == '-' {
						continue
					}
					data[slots[i].backup] = source
					source = ids[i]
				}
				if len(data) == 0 {
					source = ids[0]
				}
				got, err := p.PreviousUpdates(t.Context(), source, func(ctx context.Context, path string) (string, error) {
					if data[path] == "" {
						t.Fatal("unexpected directory")
					}
					return data[path], ctx.Err()
				})
				if (err == nil) != valid {
					t.Fatalf("accepted=%v want %v", err == nil, valid)
				}
				if !valid {
					return
				}
				if len(got) != len(data) {
					t.Fatal("lost prior receipt")
				}
				for _, s := range got {
					if s.Next != source || s.Old != data[s.Backup] || s.Old == s.Next {
						t.Fatal("disconnected history")
					}
					if source == ids[0] && (s.Committed != Release25dCommitted || s.OperatorManifest != Release25dMaintenanceManifest ||
						s.Operator != filepath.Dir(p.Release25dMaintenance().Recovery) || s.Vault != p.Release25dMaintenanceVault()) {
						t.Fatal("former operator not pinned to its own vault")
					}
					source = s.Old
				}
				if !p.RefreshSlot().supportsHistory(got) || p.RecoverySlot(false).supportsHistory(got) != (latestRetained < 0) {
					t.Fatal("unrecognized current slot")
				}
				for i, g := range []TrialPaths{p.Release25dSlot(), p.PathSlot(), p.QualitySlot()} {
					if g.supportsHistory(got) != (i == latestRetained) {
						t.Fatal("history bound to wrong service slot")
					}
				}
			})
		}
	}
}

func TestCollectorUpgradeRejectsMixedSources(t *testing.T) {
	for _, kind := range []string{"clean", "migrated"} {
		p := historyTree(t)
		stageHistory(t, p, 0, true)
		source := release.Managed25dFull
		prior := ManagedPathFull
		other := CleanPath
		if kind == "clean" {
			source, prior, other = Clean25d, CleanPath, ManagedPathFull
		}
		for _, archive := range []string{"unknown", source, other} {
			if _, err := p.PreviousUpdates(t.Context(), source, func(context.Context, string) (string, error) { return archive, nil }); err == nil {
				t.Fatal("accepted wrong archive for", kind)
			}
		}
		for _, live := range []string{prior, other, "unknown"} {
			if _, err := p.PreviousUpdates(t.Context(), live, func(context.Context, string) (string, error) { return prior, nil }); err == nil {
				t.Fatal("accepted orphan archive")
			}
		}
	}
}

func TestUpgradeRecovery25dExactPairs(t *testing.T) {
	ids := []string{"unknown", release.Managed25dRecovery, release.Managed25eRecovery, release.Managed25gRecovery, release.RevisionRecoveryManifest, release.ManagedPathRecovery, ManagedQualityRecovery}
	for _, base := range ids {
		for _, next := range ids {
			want := base == release.Managed25dRecovery && (next == release.Managed25eRecovery || next == release.Managed25gRecovery)
			if verifiedSupplement(release.Managed25dFull, base, next) != want || verifiedSupplement(ManagedPathFull, base, next) || verifiedSupplement(Clean25d, base, next) {
				t.Fatal("accepted a supplement for a different migration")
			}
		}
	}
}
func TestCollectorUpgradeCompilerByInventory(t *testing.T) {
	for _, tc := range []struct{ id, goVersion string }{
		{CleanFirst, release.WindowsLegacyGo}, {CleanDesktop, release.WindowsLegacyGo},
		{CleanQuality, release.WindowsLegacyGo}, {CleanPath, release.WindowsLegacyGo},
		{Clean25d, release.WindowsGo}, {"target", release.WindowsGo},
		{"", ""}, {"other", ""},
	} {
		for _, compiler := range []string{"", release.WindowsLegacyGo, release.WindowsGo, "unexpected"} {
			want := tc.goVersion != "" && tc.goVersion == compiler
			if validCleanToolchain(tc.id, "target", compiler) != want {
				t.Fatal("toolchain crossed releases", tc.id, compiler)
			}
		}
	}
}
