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

func TestPathReleasePinsAndPurpose(t *testing.T) {
	if public(windowsupdate.RestoredRecovery) == nil || targetRecovery == windowsupdate.RestoredRecovery ||
		windowsupdate.Full == windowsupdate.RestoredFull || windowsupdate.RestoredFull != release.Managed25dFull ||
		windowsupdate.RestoredRecovery != release.Managed25dRecovery || prior25eRecovery != release.Managed25eRecovery ||
		release.ApprovedWindowsPair(windowsupdate.RestoredFull, windowsupdate.RestoredRecovery) ||
		release.ApprovedWindowsPair(windowsupdate.Full, windowsupdate.RestoredRecovery) {
		t.Fatal("restored exception widened the prepared-only release set")
	}
	pins := map[string]bool{}
	for _, id := range []string{windowsupdate.Full, windowsupdate.Clean, targetMSI, targetRecovery} {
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
