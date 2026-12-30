//go:build windows && amd64

package winsetup

import (
	"strings"
	"testing"
)

func TestStepsRequireExplicitMethodAndReview(t *testing.T) {
	for _, r := range []route{clean, preserve, resume} {
		for _, preview := range []bool{false, true} {
			s := newSetupSteps(report(observed(r), nil), preview, "")
			if s.choose(r) || s.page != welcomeStep {
				t.Fatal("method accepted before welcome")
			}
			nextPage(t, &s, methodStep)
			nextPage(t, &s, methodStep)
			for _, other := range []route{clean, preserve, resume, blocked, ""} {
				if other != r && s.choose(other) {
					t.Fatal("accepted an unavailable method", other)
				}
			}
			if !s.choose(r) {
				t.Fatal("could not choose", r)
			}
			nextPage(t, &s, reviewStep)
			s.back()
			if s.page != methodStep || s.chosen != r {
				t.Fatal("going back lost selection")
			}
			s.back()
			nextPage(t, &s, methodStep)
			nextPage(t, &s, reviewStep)
			p := s.text()
			if p.heading == "" || p.body == "" || p.footer == "" || (preview != strings.Contains(p.next, "预览")) {
				t.Fatal("missing review or wrong final button")
			}
			if r == clean && (strings.Contains(p.body, "迁移") || !strings.Contains(p.body, "登录")) {
				t.Fatal("a first-time user should go directly to installation")
			}
			if r == preserve && !strings.Contains(p.body, "15 分钟") {
				t.Fatal("missing rollback window")
			}
			if r == resume && !strings.Contains(p.body, "原截止时间") {
				t.Fatal("missing recovery deadline warning")
			}
			want := r
			if preview {
				want = ""
			}
			if chosen, closed := s.next(); !closed || chosen != want {
				t.Fatalf("decision %q closed %v", chosen, closed)
			}
		}
	}
}

func nextPage(t *testing.T, s *setupSteps, expected setupStep) {
	t.Helper()
	if chosen, closed := s.next(); chosen != "" || closed || s.page != expected {
		t.Fatalf("expected page %d, got %d / %q / %v", expected, s.page, chosen, closed)
	}
}

func TestStepsNoImplicitWrite(t *testing.T) {
	for _, s := range []setupSteps{
		newSetupSteps(report(observed(blocked), nil), false, ""),
		newSetupSteps(report(observed(clean), nil), false, "缺少安装组件"),
		newSetupSteps(report(observed(preserve), nil), true, "缺少迁移组件"),
	} {
		nextPage(t, &s, methodStep)
		if s.text().footer == "" || s.choose(clean) || s.choose(preserve) || s.choose(resume) {
			t.Fatal("missing refusal or fallback")
		}
		if action, stop := s.next(); action != "" || !stop {
			t.Fatal("blocked method wrote data")
		}
	}
	for _, s := range []setupSteps{
		{page: reviewStep, eligible: preserve, chosen: clean},
		{page: reviewStep, eligible: resume, chosen: preserve},
		{page: reviewStep, eligible: clean},
		{page: completeStep, completed: "complete"},
	} {
		if chosen, stop := s.next(); !stop || chosen != "" {
			t.Fatal("unexpected action on close")
		}
	}
}

func TestCompletedInstallNextSteps(t *testing.T) {
	for _, restart := range []bool{false, true} {
		s := completedInstall(restart)
		p := s.text()
		if s.page != completeStep || strings.Contains(p.body, "重启") != restart ||
			s.restartRequired != restart || strings.Contains(p.description, "不会重启电脑") != restart ||
			restart && (!strings.Contains(p.body, "打开客户端") || !strings.Contains(p.body, "重新打开这份安装包") ||
				!strings.Contains(p.next, "关闭") || !strings.Contains(p.heading, "重启后")) ||
			!strings.Contains(p.body, "Observer-Desktop.exe") || !strings.Contains(p.body, "登录 Tailscale") ||
			!strings.Contains(p.footer, "稍后在客户端开启") || strings.Contains(p.body, "添加采集器") {
			t.Fatal("missing installation result or incorrect restart instruction")
		}
		s.back()
		if chosen, stop := s.next(); s.page != completeStep || !stop || chosen != "" {
			t.Fatal("completion should not rerun installation")
		}
	}
}
