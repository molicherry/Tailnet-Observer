//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/migrationcheck"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func localFixture(t *testing.T, version string) localSample {
	t.Helper()
	transport := prefTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.Host != "local-tailscaled.sock" || req.Body != nil {
			t.Fatal("unexpected request")
		}
		var data string
		switch req.URL.RequestURI() {
		case "/localapi/v0/status?peers=false":
			data = `{"Version":"` + version + `","BackendState":"Running","TUN":true,"Self":{"HostName":"hidden-fixture","DNSName":"fixture.example.invalid","ID":"node-fixture","UserID":45678901,"InNetworkMap":true,"Tags":["tag:private-name"],"KeyExpiry":"2099-01-01T00:00:00Z"},"CurrentTailnet":{"StableID":"network-fixture","MagicDNSEnabled":true},"TailscaleIPs":["100.64.0.9","fd7a:115c:a1e0::9"],"AuthURL":"https://login.example.invalid/private-marker"}`
		case "/localapi/v0/prefs":
			data = `{"WantRunning":true,"LoggedOut":false,"ForceDaemon":true,"NetfilterMode":2,"Persist":{"PrivateMachineKey":"private-marker"},"Secret":"credential-fixture"}`
		default:
			t.Fatal("unexpected endpoint")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
	})
	return sampleOriginal(t.Context(), transport, func(context.Context) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("100.64.0.9"), netip.MustParseAddr("fd7a:115c:a1e0::9")}, nil
	})
}

func assertSafe(t *testing.T, text string) {
	t.Helper()
	for _, secret := range []string{"hidden-fixture", "example.invalid", "node-fixture", "45678901", "tag:private-name", "network-fixture", "100.64.0.9", "fd7a:", "private-marker", "credential-fixture", "abcdef012", "defabc123", "https://", "C:\\", "server-state.conf"} {
		if strings.Contains(text, secret) {
			t.Fatal("diagnostic included a private value")
		}
	}
}

func TestAuthenticatedStockRevision(t *testing.T) {
	const file, stamp, sum = "1.106.6", msi1066Stamp, msi1066Service
	for _, tc := range []struct {
		file, sha, first, second string
		ok                       bool
	}{
		{file, sum, stamp, stamp, true},
		{file, "", stamp, stamp, false},
		{file, strings.Repeat("b", 64), stamp, stamp, false},
		{"1.106.5", sum, stamp, stamp, false},
		{file, sum, file, file, false},
		{file, sum, stamp, file, false},
		{file, sum, stamp + "c", stamp + "c", false},
	} {
		a, b := localFixture(t, tc.first), localFixture(t, tc.second)
		var r diagnosticLog
		r.measuredLive(a, b, tc.file, tc.sha, time.Now())
		r.explainRevision(tc.file, tc.sha, a, b)
		out := r.view(time.Now()).text
		if (r.first == nil) != tc.ok || r.revised != tc.ok || strings.Contains(out, "[通过] VER02") != tc.ok || strings.Contains(out, stamp) || strings.Contains(out, sum) {
			t.Fatal("unexpected revision decision")
		}
		assertSafe(t, out)
	}
}

func TestDiagnosticRuntimeBuild(t *testing.T) {
	for _, tc := range []struct {
		version, label string
		invalid        bool
	}{
		{"1.106.6", "1.106.6", false},
		{"1.106.6-tabcdef012-gdefabc123", "1.106.6", false},
		{"1.106.6-1-tabcdef012-gdefabc123", "1.106.6-1", true},
		{"1.106.6-13-tabcdef012", "1.106.6-13", true},
		{"1.106.4", "1.106.4", true},
		{"1.106.7", "1.106.7", true},
		{"1.106.6-private-marker", "未识别", true},
		{"1.106.6-1-tabcdef012-gdefabc123-private-marker", "未识别", true},
		{"private-marker", "未识别", true},
	} {
		t.Run(tc.version, func(t *testing.T) {
			s := localFixture(t, tc.version)
			r := diagnosticLog{}
			r.live(s, s, "1.106.6", time.Now())
			view := r.view(time.Now())
			if tc.invalid != errors.Is(r.first, errRuntimeStamp) || tc.invalid != (len(r.issues) == 1) || !strings.Contains(view.text, "VER02  运行版本 "+tc.label) {
				t.Fatalf("version %q produced %d issues, codes %v", tc.version, len(r.issues), r.issues)
			}
			if !tc.invalid && len(r.issues) != 0 {
				t.Fatal("blocked accepted build")
			}
			if !strings.Contains(view.text, "[通过] VPN04") || strings.Contains(view.text, "[通过] FILE") {
				t.Fatal("incorrect session claims")
			}
			assertSafe(t, view.text+view.headline)
		})
	}
}

func TestDiagnosticCollectsMultipleFailures(t *testing.T) {
	s := localFixture(t, "1.106.6-1-tabcdef012-gdefabc123")
	s.state.Self.Expired = true
	s.prefs.ForceDaemon = false
	s.prefs.ExitNodeID = "private-marker"
	s.prefs.AdvertiseRoutes = []migrationcheck.OpaqueEntry{{}}
	s.prefs.RemoteConfig = true
	s.kernel = s.kernel[:1]
	r := diagnosticLog{}
	r.live(s, s, "1.106.6", time.Now())
	result := r.view(time.Now())
	for _, code := range []string{"VER02", "VPN04", "ID02", "NET04", "ROLE01", "ROLE05", "ROLE10"} {
		if !strings.Contains(result.text, "[检查] "+code) {
			t.Fatal("missing independent failure", code)
		}
	}
	if len(r.issues) != 7 || !strings.Contains(result.headline, "VER02") || !strings.Contains(result.text, "[通过] NET03") {
		t.Fatal("incorrect assertion count or address family")
	}
	assertSafe(t, result.text)
	var trace attemptTrace
	trace.add(stepChecked)
	trace.failure(errors.New("private-marker"), r)
	var fresh diagnosticLog
	fresh.history(trace)
	after := fresh.view(time.Now())
	if len(fresh.issues) != 0 || !strings.Contains(after.text, strings.Join(r.issues, "、")) || !strings.Contains(after.text, "未执行切换") {
		t.Fatal("lost failure evidence or attributed earlier failure to current state")
	}
	assertSafe(t, after.text)
}

func TestDiagnosticOfficialRevisionIsExplanationOnly(t *testing.T) {
	for _, tc := range []struct {
		file, digest, next, want string
		unavailable              bool
	}{
		{"1.106.6", msi1066Service, msi1066Stamp, "安装包一致", false},
		{"1.106.6", "private-marker", msi1066Stamp, "样本不同", false},
		{"1.106.4", msi1066Service, msi1066Stamp, "", false},
		{"1.106.6", msi1066Service, "1.106.6-1-tabcdef012", "", false},
		{"1.106.6", msi1066Service, msi1066Stamp, "", true},
	} {
		a, b := localFixture(t, msi1066Stamp), localFixture(t, tc.next)
		if tc.unavailable {
			b.stateErr = errors.New("private-marker")
		}
		var r diagnosticLog
		r.live(a, b, tc.file, time.Now())
		r.explainRevision(tc.file, tc.digest, a, b)
		out := r.view(time.Now()).text
		if r.first == nil || strings.Contains(out, "VER03") != (tc.want != "") || !strings.Contains(out, tc.want) {
			t.Fatal("unverified service recognized or revision accepted")
		}
		for _, field := range []string{msi1066Service, msi1066Stamp, "30c547a20", "232ccd588"} {
			if strings.Contains(out, field) {
				t.Fatal("raw build evidence exposed")
			}
		}
		assertSafe(t, out)
	}
}

func TestDiagnosticDriftAndIncompleteEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		change     func(*localSample)
	}{
		{"node", "ID03", func(b *localSample) { b.state.Self.ID = "different" }},
		{"user", "ID03", func(b *localSample) { b.state.Self.UserID++ }},
		{"name", "ID03", func(b *localSample) { b.state.Self.DNSName = "different" }},
		{"network", "ID03", func(b *localSample) { b.state.CurrentTailnet.StableID = "different" }},
		{"tag", "ID03", func(b *localSample) { b.state.Self.Tags = nil }},
		{"policy", "POL03", func(b *localSample) { b.prefs.ShieldsUp = true }},
		{"dns", "POL01", func(b *localSample) { b.state.CurrentTailnet.MagicDNSEnabled = false }},
		{"version", "VER02", func(b *localSample) { b.state.Version = "1.106.4" }},
		{"login", "VPN03", func(b *localSample) { b.prefs.LoggedOut = true }},
		{"no self", "ID01", func(b *localSample) { b.state.Self = nil }},
		{"no network", "ID01", func(b *localSample) { b.state.CurrentTailnet = nil }},
		{"SSH", "POL04", func(b *localSample) { b.prefs.RunSSH = true }},
		{"duplicated", "NET02", func(b *localSample) { b.state.TailscaleIPs = append(b.state.TailscaleIPs, b.state.TailscaleIPs[0]) }},
		{"adapter", "NET01", func(b *localSample) { b.adapterErr = errors.New("private-marker") }},
		{"prefs", "API02", func(b *localSample) { b.prefsErr = errors.New("private-marker") }},
		{"status", "API01", func(b *localSample) { b.stateErr = errors.New("private-marker") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := localFixture(t, "1.106.6"), localFixture(t, "1.106.6")
			tc.change(&b)
			var log diagnosticLog
			log.live(a, b, "1.106.6", time.Now())
			view := log.view(time.Now())
			if log.first == nil || !strings.Contains(view.text, "[检查] "+tc.code) {
				t.Fatal("did not report drift", tc.code)
			}
			if b.stateErr != nil && strings.Contains(view.text, "[通过] ID01") || b.prefsErr != nil && strings.Contains(view.text, "[通过] VPN04") || b.adapterErr != nil && strings.Contains(view.text, "[通过] NET03") {
				t.Fatal("unsupported positive claim")
			}
			assertSafe(t, view.text)
		})
	}
}

func TestDiagnosticHistoryAndCancellation(t *testing.T) {
	var trace attemptTrace
	for range 50 {
		trace.add(stepChecked)
		trace.failure(errors.Join(errPair, errors.New("private-marker")), diagnosticLog{})
	}
	if len(trace) != 12 {
		t.Fatal("unbounded trace")
	}
	r := diagnosticLog{}
	r.history(trace)
	i := observed(preserve)
	i.stock.ServerX64, i.stock.Workstation = false, true
	i.private, i.recovery, i.stock.Destination = "present", "present", "present"
	i.evidence = preparedOnly
	r.machine(i, 22631, true)
	r.recovery(t.Context(), Keys{}, windowsfull.TrialPaths{}, inspection{private: "missing", recovery: "missing", noGuard: true}, nil)
	if !strings.Contains(r.view(time.Now()).text, "已有准备组件") || len(r.issues) != 0 {
		t.Fatal("wrong phase")
	}
	assertSafe(t, r.view(time.Now()).text)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rt := prefTransport(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected service probe"); return nil, nil })
	if readPrivate(ctx, rt, "prefs", nil) != context.Canceled || readPrivate(t.Context(), rt, "status", nil) == nil {
		t.Fatal("unsupported query")
	}
	if showLog(ctx, nil) != context.Canceled {
		t.Fatal("cancelled dialog opened")
	}
}

func TestDiagnosticInSetupFailure(t *testing.T) {
	for _, tc := range []struct {
		stage   attemptStep
		problem error
		expect  string
	}{
		{stepStage, errPackage, "安装组件"},
		{stepStage, fs.ErrPermission, "拒绝访问"},
		{stepStage, fs.ErrExist, "目标位置"},
		{stepStage, fs.ErrNotExist, "未找到必需"},
		{stepStage, context.DeadlineExceeded, "规定时间"},
		{stepWizard, ErrExplained, "迁移向导已显示错误"},
		{stepWizard, errors.New("private-marker"), "未能完成"},
		{stepClean, installerExit(45678901), "未确认安装成功"},
	} {
		var trace attemptTrace
		trace.add(tc.stage)
		trace.failure(errors.Join(tc.problem, errors.New("private-marker")), diagnosticLog{})
		var r diagnosticLog
		r.history(trace)
		result := r.view(time.Now())
		if !strings.Contains(result.text, tc.expect) || !strings.Contains(result.text, "[未完成]") || !strings.Contains(result.headline, "未确认完成") {
			t.Fatal("missing action failure or misleading status", tc.expect)
		}
		assertSafe(t, result.text)
	}
	for _, code := range []int{1602, 1603, 1618, 1619, 1620, 1625, 1633, 1638} {
		message := problemMessage(errors.Join(installerExit(code), errors.New("private-marker")))
		if !strings.Contains(message, "MSI "+strconv.Itoa(code)) {
			t.Fatal("missing known MSI result", code)
		}
		assertSafe(t, message)
	}
}

func TestWizardNoticeAndCurrentRecoveryAreSeparate(t *testing.T) {
	var trace attemptTrace
	trace.add(stepWizard)
	notice := windowsfull.WizardNotice{Trial: "MIG02", Recovery: "TIMEOUT"}
	err := explainedWizardError([]byte(notice.Line()))
	if !errors.Is(err, ErrExplained) {
		t.Fatal("should not show a second error dialog")
	}
	trace.failure(errors.Join(err, errors.New("private-marker")), diagnosticLog{})
	for _, phase := range []string{"console-required", "recovering", "restored"} {
		i := observed(resume)
		i.stock = observed(preserve).stock
		var r diagnosticLog
		r.history(trace)
		r.recordPhase(i, phases[phase])
		v := r.view(time.Now())
		if !strings.Contains(v.text, notice.Error()) || !strings.Contains(v.text, phases[phase]) || strings.Contains(v.text, "未返回具体项目") || !r.priorFailure {
			t.Fatal("lost prior failure or live status")
		}
		if (r.first == nil) != (phase == "restored") || strings.Contains(v.text, "原版进程正在运行") != (phase == "console-required") {
			t.Fatal("running process incorrectly settled the recovery record")
		}
		assertSafe(t, v.text)
	}
	for _, state := range []string{"stopped", "missing", "unknown"} {
		i := observed(preserve)
		i.stock.Service = state
		var r diagnosticLog
		r.recordPhase(i, phases["console-required"])
		if r.first == nil || strings.Contains(r.view(time.Now()).text, "原版进程正在运行") {
			t.Fatal("invented stock readiness")
		}
	}
}

func TestWizardNoticeRejectsUnknownOutput(t *testing.T) {
	const line = "OW1 MIG02 TIMEOUT\n"
	for _, data := range []string{"", "private-marker", line + line, line + "private-marker", "OW2 MIG02 TIMEOUT\n", "OW1 MIG02 CHECK",
		"OW1 - CHECK\n", "OW1 MIG02 READY\n", "OW1 private-marker WAIT\n", "OW1 MIG02 TIMEOUT\x00\n", "OW1  MIG02 WAIT\n", strings.Repeat("a", 4096)} {
		err := explainedWizardError([]byte(data))
		if err != ErrExplained {
			t.Fatal("noncanonical or old wizard output was trusted")
		}
		var trace attemptTrace
		trace.failure(err, diagnosticLog{})
		var r diagnosticLog
		r.history(trace)
		result := r.view(time.Now()).text
		if !strings.Contains(result, "未返回具体项目") || strings.Contains(result, "MIG02") {
			t.Fatal("missing safe legacy fallback")
		}
		assertSafe(t, result)
	}
}

func TestWizardNoticeChildExit(t *testing.T) {
	const key = "OBSERVER_TEST_WIZARD_NOTICE"
	if scenario := os.Getenv(key); scenario != "" {
		msg := "OW1 MIG02 TIMEOUT\n"
		switch scenario {
		case "old":
			msg = ""
		case "extra":
			msg += "private-marker\n"
		case "too-long":
			msg += strings.Repeat("private-marker", 500)
		}
		if _, err := os.Stdout.WriteString(msg); err != nil {
			os.Exit(2)
		}
		switch scenario {
		case "ok":
			os.Exit(0)
		case "other":
			os.Exit(1)
		}
		os.Exit(4)
	}
	for _, scenario := range []string{"reported", "old", "extra", "too-long", "ok", "other"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			self, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			child := exec.CommandContext(ctx, self, "-test.run=^TestWizardNoticeChildExit$")
			child.Env = append(os.Environ(), key+"="+scenario)
			err = runMigrationWizard(child)
			var notice windowsfull.WizardNotice
			if (err == nil) != (scenario == "ok") || errors.Is(err, ErrExplained) != (scenario != "ok" && scenario != "other") ||
				errors.As(err, &notice) != (scenario == "reported") || scenario == "reported" && notice.Line() != "OW1 MIG02 TIMEOUT\n" {
				t.Fatal("exit code or redacted notice changed")
			}
			if err != nil {
				assertSafe(t, err.Error())
			}
		})
	}
}
