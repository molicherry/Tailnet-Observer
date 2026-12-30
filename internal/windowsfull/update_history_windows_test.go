//go:build windows && amd64

package windowsfull

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

func historyTree(t *testing.T) TrialPaths {
	t.Helper()
	dir := t.TempDir()
	return TrialPaths{FullDir: filepath.Join(dir, "apps", "Full"), Private: filepath.Join(dir, "data", "Recovery")}
}

func stageHistory(t *testing.T, p TrialPaths, which int, managed bool) {
	t.Helper()
	slot := p.previousSlots()[which]
	if err := os.MkdirAll(slot.backup, 0700); err != nil {
		t.Fatal(err)
	}
	if managed {
		if err := os.MkdirAll(slot.vault, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(slot.vault, slot.committed), []byte("masked"), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHistoryWalkUsesOnlyTheExactPredecessors(t *testing.T) {
	for _, clean := range []bool{false, true} {
		first, quality, path := release.RevisionFullManifest, ManagedQualityFull, ManagedPathFull
		if clean {
			first, quality, path = CleanFirst, CleanQuality, CleanPath
		}
		for _, tc := range []struct {
			label, source, pathBackup, qualityBackup string
			modes                                    string // newest first. M = independent, R = retained, - = absent
			ok                                       bool
		}{
			{"direct", path, "", "", "--", true},
			{"old", first, "", "", "--", true},
			{"one retained", quality, "", first, "-R", !clean},
			{"one independent", quality, "", first, "-M", true},
			{"skipped quality", path, first, "", "M-", true},
			{"direct quality", path, quality, "", "M-", true},
			{"both", path, quality, first, "MM", true},
			{"retained twice", path, quality, first, "RR", !clean},
			{"converted", path, quality, first, "MR", !clean},
			{"reverse conversion", path, quality, first, "RM", false},
			{"stale quality", path, "", first, "-M", false},
			{"disconnected", path, first, first, "MM", false},
			{"later backup", quality, path, "", "M-", false},
			{"repeat", path, path, "", "M-", false},
			{"reversed", quality, "", path, "-M", false},
			{"foreign path", path, "unknown", "", "M-", false},
			{"foreign live", "unknown", "", "", "--", false},
			{"clean into migrated", path, func() string {
				if clean {
					return ManagedQualityFull
				}
				return CleanQuality
			}(), "", "M-", false},
		} {
			t.Run(map[bool]string{true: "clean/", false: "migrated/"}[clean]+tc.label, func(t *testing.T) {
				p := historyTree(t)
				dirs := []string{p.PathBackup(), p.QualityBackup()}
				gotPaths, wantPaths := []string{}, []string{}
				for i, kind := range tc.modes {
					if kind != '-' {
						stageHistory(t, p, i+1, kind == 'M')
						wantPaths = append(wantPaths, dirs[i])
					}
				}
				read := func(ctx context.Context, name string) (string, error) {
					gotPaths = append(gotPaths, name)
					switch name {
					case dirs[0]:
						return tc.pathBackup, nil
					case dirs[1]:
						return tc.qualityBackup, nil
					}
					t.Fatal("unrecognized archive")
					return "", errTrial
				}
				steps, err := p.PreviousUpdates(t.Context(), tc.source, read)
				if (err == nil) != tc.ok {
					t.Fatalf("history classification: %v", err)
				}
				if !tc.ok {
					return
				}
				if len(steps) != len(wantPaths) || !reflect.DeepEqual(gotPaths, wantPaths) {
					t.Fatal("unexpected traversal")
				}
				from := tc.source
				for index, step := range steps {
					slot := p.previousSlots()[1]
					mode := tc.modes[0]
					if step.Backup == dirs[1] {
						slot = p.previousSlots()[2]
						mode = tc.modes[1]
					}
					if step.Next != from || step.Backup != wantPaths[index] || step.Managed != (mode == 'M') ||
						step.Vault != slot.vault || step.Committed != slot.committed || step.Operator != slot.operator || step.OperatorManifest != slot.operatorManifest {
						t.Fatal("release identity mismatch")
					}
					from = step.Old
				}
				if !p.RefreshSlot().supportsHistory(steps) {
					t.Fatal("prepared operator not recognized")
				}
				retaining := !clean && (tc.modes[0] == 'R' || tc.modes[1] == 'R')
				if p.RecoverySlot(false).supportsHistory(steps) == retaining ||
					p.PathSlot().supportsHistory(steps) != (tc.modes[0] == 'R') ||
					p.QualitySlot().supportsHistory(steps) != (tc.modes[0] != 'R' && tc.modes[1] == 'R') {
					t.Fatal("wrong active guard")
				}
			})
		}
	}
}

func TestHistoricalStagingAndUnreadableArchivesBlockBeforeActivation(t *testing.T) {
	sentinel := errors.New("unreadable")
	for _, index := range []int{0, 1, 2} {
		for _, feature := range []string{"pending", "incoming", "orphan", "bad-directory", "unreadable", "canceled"} {
			t.Run(feature, func(t *testing.T) {
				p := historyTree(t)
				slot := p.previousSlots()[index]
				called := false
				if err := os.MkdirAll(slot.vault, 0700); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var err error
				switch feature {
				case "pending":
					err = os.WriteFile(filepath.Join(slot.vault, MaintenancePending), []byte("pending"), 0600)
				case "incoming":
					err = os.MkdirAll(slot.incoming, 0700)
				case "orphan":
					err = os.WriteFile(filepath.Join(slot.vault, slot.committed), []byte("receipt"), 0600)
				case "bad-directory":
					err = os.MkdirAll(filepath.Join(slot.vault, slot.committed), 0700)
				case "unreadable":
					stageHistory(t, p, index, true)
				case "canceled":
					cancel()
				}
				if err != nil {
					t.Fatal(err)
				}
				_, err = p.PreviousUpdates(ctx, slot.clean, func(context.Context, string) (string, error) { called = true; return "", sentinel })
				if err == nil || called != (feature == "unreadable") || (called && !errors.Is(err, sentinel)) {
					t.Fatal("history did not fail closed", err)
				}
			})
		}
	}
}

func TestFourIndependentUpgradeSlots(t *testing.T) {
	p := historyTree(t)
	seen := map[string]bool{}
	for _, name := range []string{p.FullDir, p.QualityNext(), p.QualityBackup(), p.PathNext(), p.PathBackup(), p.Release25dBackup(), p.Release25dNext(), p.RefreshNext(), p.RefreshBackup(),
		p.RecoverySlot(false).Recovery, p.RecoverySlot(true).Recovery, p.QualitySlot().Recovery, p.PathSlot().Recovery, p.Release25dSlot().Recovery, p.RefreshSlot().Recovery,
		p.Private, p.QualityMaintenanceVault(), p.PathMaintenanceVault(), p.Release25dMaintenanceVault(), p.MaintenanceVault(),
		p.QualityMaintenance().Recovery, p.PathMaintenance().Recovery, p.Release25dMaintenance().Recovery, p.Maintenance().Recovery, QualityCommitted, PathCommitted, Release25dCommitted, MaintenanceCommitted} {
		if name == "" || seen[name] {
			t.Fatal("overlapping paths")
		}
		seen[name] = true
	}
	if !p.PathSlot().UsesPathRecovery() || p.PathSlot().UsesRefreshRecovery() || p.PathMaintenance().UsesMaintenance() ||
		!p.Release25dSlot().Uses25dRecovery() || p.Release25dSlot().UsesRefreshRecovery() || p.Release25dMaintenance().UsesMaintenance() || !p.RefreshSlot().UsesRefreshRecovery() || p.RefreshSlot().Uses25dRecovery() || p.RefreshSlot().UsesPathRecovery() || !p.Maintenance().UsesMaintenance() {
		t.Fatal("service slot alias")
	}
}
