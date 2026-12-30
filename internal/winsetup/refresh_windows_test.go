//go:build windows && amd64

package winsetup

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestRefreshPreparationWarning(t *testing.T) {
	untrusted := errors.New("untrusted detail")
	for _, tc := range []struct {
		cause error
		want  string
	}{
		{errGuardUnknown, "暂停升级"},
		{errors.Join(errGuardUnknown, errGuardReverted, errGuardRestart), "暂停升级"},
		{errors.Join(errGuardReverted, errGuardRestart), "已核实原恢复服务正在运行"},
		{errGuardConfig, "核对 TailnetObserverRecovery"},
		{errPair, "准备检查没有通过"},
	} {
		got := refreshPreparationWarning(errors.Join(tc.cause, untrusted))
		if !strings.Contains(got, tc.want) || !strings.Contains(got, "尚未请求切换 VPN") || strings.Contains(got, untrusted.Error()) {
			t.Fatal("unexpected or unsanitized recovery message")
		}
	}
}

func TestRefreshSlotPairs(t *testing.T) {
	base := windowsfull.TrialPaths{FullDir: filepath.Join(t.TempDir(), "Tailnet Observer Full")}
	v4 := base.RefreshSlot()
	if !v4.UsesRefreshRecovery() || v4.UsesUpdatedRecovery() || v4.RefreshSlot() != v4 || v4.RefreshBackup() == v4.RefreshNext() {
		t.Fatal("ambiguous slots")
	}
	for _, prior := range []windowsfull.TrialPaths{base.RecoverySlot(false), base.RecoverySlot(true), base.QualitySlot(), base.PathSlot(), base.Release25dSlot(), base.CollectorSlot()} {
		g := nativeGuard{p: prior, refresh: true}
		if prior.UsesRefreshRecovery() || g.slot(false) != prior || g.slot(true) != v4 {
			t.Fatal("wrong refresh pair")
		}
		for _, next := range []bool{false, true} {
			path := windowsfull.RecoveryCommand(g.slot(next).Recovery)
			if got, err := g.match(strings.ToUpper(path)); err != nil || got != next {
				t.Fatal("not canonical", err)
			}
			for _, alt := range []string{path + " --admin", path + " ", windowsfull.RecoveryCommand(base.RecoverySlot(!prior.UsesUpdatedRecovery()).Recovery)} {
				if _, err := g.match(alt); err == nil {
					t.Fatal("untrusted service command")
				}
			}
		}
		if _, err := slotFor(prior, windowsfull.RecoveryCommand(v4.Recovery)); err == nil {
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
