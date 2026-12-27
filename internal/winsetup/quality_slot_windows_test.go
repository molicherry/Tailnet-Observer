//go:build windows && amd64

package winsetup

import (
	"path/filepath"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestGuardUsesActualPreviousSlotForRestore(t *testing.T) {
	p := windowsfull.TrialPaths{FullDir: filepath.Join(t.TempDir(), "Full")}
	old := p.QualitySlot()
	known := nativeGuard{p: old}
	move := nativeGuard{p: old, refresh: true}
	if known.slot(true) != old || move.slot(false) != old || move.slot(true) != p.RefreshSlot() {
		t.Fatal("lost v3 before service switch")
	}
	for _, legacy := range []windowsfull.TrialPaths{p.RecoverySlot(true), p.RecoverySlot(false), p.QualityMaintenance(), p.Maintenance()} {
		if _, err := move.match(windowsfull.RecoveryCommand(legacy.Recovery)); err == nil {
			t.Fatal("accepted unrelated service")
		}
	}
	if _, err := slotFor(p, windowsfull.RecoveryCommand(old.Recovery)); err == nil {
		t.Fatal("v3 used as original")
	}
}
