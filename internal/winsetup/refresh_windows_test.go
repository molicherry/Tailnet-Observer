//go:build windows && amd64

package winsetup

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestRefreshSlotPairs(t *testing.T) {
	base := windowsfull.TrialPaths{FullDir: filepath.Join(t.TempDir(), "Tailnet Observer Full")}
	v3 := base.RefreshSlot()
	if !v3.UsesRefreshRecovery() || v3.UsesUpdatedRecovery() || v3.RefreshSlot() != v3 || v3.RefreshBackup() == v3.RefreshNext() {
		t.Fatal("ambiguous slots")
	}
	for _, v2 := range []bool{false, true} {
		prior := base.RecoverySlot(v2)
		g := nativeGuard{p: prior, refresh: true}
		if prior.UsesRefreshRecovery() || g.slot(false) != prior || g.slot(true) != v3 {
			t.Fatal("wrong refresh pair")
		}
		for _, next := range []bool{false, true} {
			path := windowsfull.RecoveryCommand(g.slot(next).Recovery)
			if got, err := g.match(strings.ToUpper(path)); err != nil || got != next {
				t.Fatal("not canonical", err)
			}
			for _, alt := range []string{path + " --admin", path + " ", windowsfull.RecoveryCommand(base.RecoverySlot(!v2).Recovery)} {
				if _, err := g.match(alt); err == nil {
					t.Fatal("untrusted service command")
				}
			}
		}
		if _, err := slotFor(prior, windowsfull.RecoveryCommand(v3.Recovery)); err == nil {
			t.Fatal("old slots were extended")
		}
	}
}

func TestRefreshRejectsUnapprovedAction(t *testing.T) {
	p := windowsfull.TrialPaths{FullDir: t.TempDir()}
	if (Keys{}).refreshStep(t.Context(), nil, p, "update-confirm") == nil {
		t.Fatal("unverified operator")
	}
	if (Keys{}).refreshAvailable(t.Context(), nil) {
		t.Fatal("missing trust")
	}
}
