package winsetup

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
)

func TestPrior25hGuardOnlyForItsExistingLocations(t *testing.T) {
	base := windowsfull.TrialPaths{FullDir: filepath.Join(t.TempDir(), "Full")}
	if prior25hRecovery == targetRecovery || prior25iRecovery == targetRecovery || prior25hFull != windowsupdate.Full {
		t.Fatal("25h compatibility requires separate operators and the same Full")
	}
	if filepath.Base(filepath.Dir(base.CollectorSlot().Recovery)) != "Tailnet Observer Recovery v6" {
		t.Fatal("changed the original 25h/25i directory")
	}
	for _, p := range []windowsfull.TrialPaths{base.RecoverySlot(false), base.CollectorSlot(), base.RefreshSlot(), base.RecoverySlot(true), base.Release25dSlot(), base.QualitySlot(), base.PathSlot(), base.Maintenance(), {}} {
		for _, e := range []recoveryEvidence{undetermined, incomplete, preparedOnly, journalPresent} {
			for _, digest := range []string{prior25hRecovery, prior25iRecovery, prior25eRecovery, targetRecovery, prior25hFull, ""} {
				want := (digest == prior25hRecovery || digest == prior25iRecovery) && (p == base.RecoverySlot(false) && (e == preparedOnly || e == journalPresent) ||
					p == base.CollectorSlot() && e == journalPresent)
				kind, ok := previousCollectorGuard(p, e, digest)
				if ok != want || ok && (kind == guard25h) != (digest == prior25hRecovery) || ok && (kind == guard25i) != (digest == prior25iRecovery) {
					t.Fatal("wrong guard compatibility decision", p.Recovery, e)
				}
			}
		}
	}
}

func TestPathReleasePinsAndPurpose(t *testing.T) {
	if public(windowsupdate.RestoredRecovery) == nil || targetRecovery == windowsupdate.RestoredRecovery ||
		windowsupdate.Full == windowsupdate.RestoredFull || windowsupdate.RestoredFull != release.Managed25dFull ||
		windowsupdate.RestoredRecovery != release.Managed25dRecovery || prior25eRecovery != release.Managed25eRecovery ||
		release.ApprovedWindowsPair(windowsupdate.RestoredFull, windowsupdate.RestoredRecovery) ||
		release.ApprovedWindowsPair(windowsupdate.Full, windowsupdate.RestoredRecovery) {
		t.Fatal("restored exception widened the prepared-only release set")
	}
	pins := map[string]bool{}
	for _, id := range []string{windowsupdate.Full, windowsupdate.Clean, targetMSI, targetRecovery, targetMaintenance, prior25hMaintenance, prior25hRecovery, prior25iRecovery} {
		if public(id) == nil || release.Recovery25d(id) || id == windowsfull.Clean25dMSI || id == release.Managed25dFull || release.RefreshSource(id) || windowsfull.CleanSource(id) || id == windowsfull.ManagedQualityRecovery || id == windowsfull.CleanQualityMSI || id == release.ManagedPathRecovery || id == windowsfull.CleanPathMSI || pins[id] {
			t.Fatal("invalid target or overlapping release generations")
		}
		pins[id] = true
	}
	base := t.TempDir()
	mark := func(a, b string) string { return "\nManaged Full inventories: " + a + "/" + b + "\n" }
	ok := mark(windowsupdate.Full, windowsupdate.Clean)
	for _, data := range []string{"", ok, mark(windowsfull.ManagedQualityFull, windowsfull.CleanQuality), mark(windowsfull.ManagedPathFull, windowsfull.CleanPath), mark(release.Managed25dFull, windowsfull.Clean25d), mark(windowsupdate.Clean, windowsupdate.Full), ok + ok, ok + "\nManaged Full inventories:unknown\n"} {
		if err := os.WriteFile(filepath.Join(base, "BUILD.txt"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if matchesMaintenance(t.Context(), base) != (data == ok) {
			t.Fatal("accepted unrelated maintenance operator")
		}
		cancelled, cancel := context.WithCancel(t.Context())
		cancel()
		if matchesMaintenance(cancelled, base) {
			t.Fatal("accepted cancelled check")
		}
	}
}
