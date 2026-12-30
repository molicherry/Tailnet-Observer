//go:build windows && amd64

package winsetup

import (
	"errors"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestOnlyFreshConsentCanInstallDesktop(t *testing.T) {
	for _, action := range []route{"", resume, details, recheck, blocked, prepareUpdate, keepUpdate, desktopOnly, configure, "unknown"} {
		if includesDesktopInstall(action) {
			t.Fatal("status or maintenance implied desktop replacement", action)
		}
	}
	if !includesDesktopInstall(clean) || !includesDesktopInstall(preserve) {
		t.Fatal("desktop missing on an explicitly completed installation")
	}
}

func TestRecommendationDoesNotPreselectDetailedMethod(t *testing.T) {
	for _, item := range []struct {
		action, want route
		label        string
	}{
		{clean, clean, "安装并打开"}, {preserve, preserve, "保留配置并安装"},
		{resume, resume, "查看安装进度"}, {blocked, recheck, "重新检查"},
	} {
		for _, preview := range []bool{false, true} {
			s := recommendedSteps(Report{Action: item.action}, preview, "")
			s.canAdopt = true
			s.openAfter = !preview && (item.action == clean || item.action == preserve)
			if s.page != recommendStep || s.viewing != "" || s.chosen != "" || s.acknowledged ||
				s.moreAvailable() != (!preview && item.action != blocked) ||
				s.canCombine() != (!preview && item.action == preserve) || s.choose(clean) {
				t.Fatal("automatic method selection or hidden permission", item.action)
			}
			want, label := item.want, item.label
			if preview {
				want, label = "", "结束预览"
			}
			if !strings.Contains(s.text().next, label) || s.canCheck() == preview {
				t.Fatal("wrong primary action", item.action)
			}
			if got, done := s.next(); !done || got != want {
				t.Fatal("wrong setup route", got)
			}
		}
	}
	s := recommendedSteps(Report{Action: clean}, false, "资料不完整")
	if got, done := s.next(); !done || got != recheck || s.moreAvailable() || s.text().body != "资料不完整" {
		t.Fatal("incomplete kit was actionable")
	}
}

func TestRecommendationRetainsOriginalUnlessExplicit(t *testing.T) {
	prepared := recommendedSteps(Report{Action: preserve, Prepared: true}, false, "")
	prepared.openAfter = true
	if text := prepared.text().description; !strings.Contains(text, "准备好") || !strings.Contains(text, "打开客户端") {
		t.Fatal("prepared installation lost its next steps")
	}
	s := recommendedSteps(Report{Action: preserve}, false, "")
	s.canAdopt = true
	s.checkOptionalRemoval(nil)
	if got, ok := s.next(); !ok || got != preserve {
		t.Fatal("removal was implicit")
	}
	s.acknowledged = true
	if got, ok := s.next(); !ok || got != preserveAndAdopt || !strings.Contains(s.text().next, "移除原版") {
		t.Fatal("removal not explicit")
	}
	s.page = methodStep
	if !s.choose(preserve) {
		t.Fatal("no detailed route")
	}
	s.back()
	if s.page != recommendStep || s.acknowledged || s.chosen != "" || s.viewing != "" || s.expanded {
		t.Fatal("back retained consent")
	}
	for _, problem := range []error{errOwnerReboot, errOwnerRebootCheck} {
		x := s
		x.checkOptionalRemoval(problem)
		if x.canCombine() || x.needsConsent() || x.deferredRemoval == "" || !strings.Contains(x.panels()[1].note, "保留原版") {
			t.Fatal("optional uninstall blocked normal migration or lost explanation")
		}
		x.acknowledged = true
		if got, ok := x.next(); !ok || got != preserve {
			t.Fatal("stale consent allowed removal")
		}
	}
}

func TestSetupGuidanceKeepsCodesInDiagnostics(t *testing.T) {
	for _, cause := range []error{errRuntimeStamp, errAdapter, errAddresses, errLiveCheck} {
		text := customerText(problemMessage(cause))
		if strings.Contains(text, "VER02") || strings.Contains(text, "诊断日志") || !strings.Contains(text, "重新检查") {
			t.Fatal("rechecking must not require decoding diagnostics")
		}
	}
	log := diagnosticLog{}
	log.fail("VPN04", "请在原客户端设置中开启无人值守。", errors.New("private-marker"))
	var trace attemptTrace
	trace.failure(errChanged, log)
	got := installationHelp(errChanged, log, trace)
	if !strings.Contains(got, "无人值守") || !strings.Contains(got, "尚未切换 VPN") ||
		strings.Contains(got, "VPN04") || strings.Contains(got, "private-marker") || !strings.Contains(trace[0].detail, "VPN04") {
		t.Fatal("preflight should identify the next action without exposing internal data")
	}
	if clean := customerText("UPD13　MON11　请退出旧版。\r\nOWN12   重启后再试。"); clean != "请退出旧版。\r\n重启后再试。" {
		t.Fatal("nested diagnostic prefixes", clean)
	}
	notice := windowsfull.WizardNotice{Trial: "MIG02", Recovery: "TIMEOUT"}
	got = installationHelp(errors.Join(ErrExplained, notice), diagnosticLog{}, nil)
	if got != notice.Instructions() || strings.Contains(got, "REC03") || strings.Contains(got, "MIG02") || !strings.Contains(got, "不要重复回退") {
		t.Fatal("lost recovery instructions")
	}
	p := setupSteps{page: problemStep, finding: got}
	if action, done := p.next(); !done || action != recheck || !p.canCheck() {
		t.Fatal("diagnostic path must not reinstall")
	}
}
