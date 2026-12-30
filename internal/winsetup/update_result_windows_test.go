//go:build windows && amd64

package winsetup

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
)

func TestUpdateOperatorRequiresCompleteBoundReply(t *testing.T) {
	for _, family := range []string{"managed", "update"} {
		action := family + "-start"
		ok := action + " verified"
		for _, end := range []string{"\n", "\r\n"} {
			if updateResult(action, 0, []byte(ok+end)) != nil {
				t.Fatal("verified response rejected")
			}
			for _, reason := range []managedProblem{managedSilentCheck, managedStartingCheck, managedConflictCheck, managedSignInCheck, managedGuardCheck, managedRollbackCheck} {
				msg := []byte(family + " " + string(reason) + end)
				if got := updateResult(action, 1, msg); got != reason {
					t.Fatalf("wrong diagnosis %v", got)
				}
				if updateResult(action, 0, msg) != managedRecordCheck || updateResult(action, 2, msg) != managedRecordCheck {
					t.Fatal("accepted mismatched exit status")
				}
			}
		}
		for _, msg := range []string{"", ok, ok + "\n\n", ok + "\nprivate-marker\n", " " + ok + "\n", ok + "\x00\n", family + "-check verified\n", family + " starting", family + " starting \n", family + " starting\nprivate-marker\n", "other starting\n", family + " private-marker\n", family + " recovery\n" + ok + "\n"} {
			for _, exit := range []int{0, 1} {
				got := updateResult(action, exit, []byte(msg))
				if got != managedRecordCheck {
					t.Fatal("accepted untrusted reply")
				}
			}
		}
		if updateResult(action, 1, []byte(ok+"\n")) != managedRecordCheck || updateResult("unknown", 0, []byte("unknown verified\n")) != managedRecordCheck {
			t.Fatal("unverified success")
		}
	}
}

func TestOriginalOnlineEvidence(t *testing.T) {
	now := time.Now()
	root := windowsfull.TrialPaths{FullDir: filepath.Join(t.TempDir(), "Full")}
	for _, kind := range []windowsfull.ManagedKind{"", windowsfull.ManagedClean, windowsfull.ManagedOwner} {
		makeSource := func() updateBaseline {
			r := updateBaseline{p: root.RefreshSlot(), image: release.Managed25dFull, sample: localFixture(t, "1.106.6-1"),
				run: recordedRun{id: strings.Repeat("a", 32), phase: "committed", version: "1.106.6"}}
			if kind == windowsfull.ManagedClean {
				r.run, r.image, r.p = recordedRun{}, windowsfull.Clean25d, root.RecoverySlot(false)
			}
			if kind == windowsfull.ManagedOwner {
				r.p = root.Release25dSlot()
			}
			return r
		}
		before := makeSource()
		if !before.sameOriginal(makeSource(), kind, now) {
			t.Fatalf("valid restored %q baseline rejected", kind)
		}
		for name, change := range map[string]func(*updateBaseline){
			"guard":      func(b *updateBaseline) { b.p = root.CollectorSlot() },
			"run":        func(b *updateBaseline) { b.run.id = strings.Repeat("b", 32) },
			"phase":      func(b *updateBaseline) { b.run.phase = "restoring" },
			"image":      func(b *updateBaseline) { b.image = windowsupdate.Full },
			"offline":    func(b *updateBaseline) { b.sample.state.BackendState = "Stopped" },
			"policy":     func(b *updateBaseline) { b.sample.prefs.ForceDaemon = false },
			"address":    func(b *updateBaseline) { b.sample.state.TailscaleIPs = nil },
			"identity":   func(b *updateBaseline) { b.sample.state.Self.ID = "changed" },
			"tailnet":    func(b *updateBaseline) { b.sample.state.CurrentTailnet.StableID = "changed" },
			"unreadable": func(b *updateBaseline) { b.sample.adapterErr = errors.New("private-marker") },
		} {
			after := makeSource()
			change(&after)
			if before.sameOriginal(after, kind, now) || after.sameOriginal(before, kind, now) {
				t.Fatalf("treated %s change as restored for %q", name, kind)
			}
		}
		if before.sameOriginal(before, "other", now) || (updateBaseline{}).sameOriginal(updateBaseline{}, kind, now) {
			t.Fatal("missing or unknown installation")
		}
	}
}

func TestRetainedSourceDiagnosticDistinguishesOldFromDamaged(t *testing.T) {
	p := windowsfull.TrialPaths{FullDir: filepath.Join(t.TempDir(), "Full")}
	run := recordedRun{id: strings.Repeat("a", 32), phase: "committed", version: "1.106.6"}
	for _, slot := range []windowsfull.TrialPaths{p.CollectorSlot(), p.RefreshSlot()} {
		before := updateBaseline{p: slot, run: run, image: release.Managed25dFull, sample: localFixture(t, "1.106.6-1")}
		var report diagnosticLog
		report.retainedSource(slot, run, before.image, before, nil)
		view := report.view(time.Now())
		assertSafe(t, view.text)
		if report.first != nil || !strings.Contains(view.text, "[通过] KIT02") || !strings.Contains(view.text, "[通过] UPD04") ||
			strings.Contains(view.text, "签名不匹配") || strings.Contains(view.headline, "已核实旧版 Full 在线") {
			t.Fatal("an intact signed source was treated as a broken target or as proof of a prior rollback")
		}
		for _, change := range []func(*updateBaseline) error{
			func(*updateBaseline) error { return errors.New("private-marker") },
			func(b *updateBaseline) error { b.p = p.QualitySlot(); return nil },
			func(b *updateBaseline) error { b.run.id = strings.Repeat("b", 32); return nil },
			func(b *updateBaseline) error { b.run.phase = "recovering"; return nil },
			func(b *updateBaseline) error { b.image = windowsupdate.Full; return nil },
			func(b *updateBaseline) error { b.sample.state.BackendState = "Stopped"; return nil },
		} {
			other := before
			err := change(&other)
			var later diagnosticLog
			later.retainedSource(slot, run, before.image, other, err)
			text := later.view(time.Now()).text
			assertSafe(t, text)
			if later.first == nil || !strings.Contains(text, "[检查] KIT02") || strings.Contains(text, "[通过]") {
				t.Fatal("bad or incomplete source presented as verified")
			}
		}
	}
}

func TestOriginalOnlinePageHasNoUpdateAction(t *testing.T) {
	for _, tc := range []struct {
		err         error
		key, detail string
	}{
		{managedProductCheck, "UPD01", "安装登记"},
		{managedImageCheck, "UPD02", "文件、版本或签名"},
		{managedServiceCheck, "UPD03", "网络服务"},
		{managedNetworkCheck, "UPD04", "设备身份和网络设置"},
		{managedLoginCheck, "UPD05", "无人值守"},
		{managedGuardCheck, "UPD06", "恢复服务"},
		{managedSnapshotCheck, "UPD07", "备份"},
		{managedStoreCheck, "UPD08", "交接记录"},
		{managedAccessCheck, "UPD09", "恢复目录"},
		{managedBusyCheck, "UPD10", "其他安装或恢复"},
		{managedCompanionCheck, "UPD13", "桌面客户端"},
		{managedTrialCheck, "UPD14", "未确认的更新"},
		{managedStartingCheck, "UPD17", "60 秒"},
		{managedSilentCheck, "UPD16", "12 秒"},
		{managedConflictCheck, "UPD18", "更新前不一致"},
		{managedSignInCheck, "UPD19", "要求重新登录"},
		{managedExpiredCheck, "UPD11", "超时"},
		{managedRollbackCheck, "UPD12", "随后已确认"},
		{managedRecordCheck, "UPD15", "没有完成"},
	} {
		var trace attemptTrace
		s := originalResult(errors.Join(errors.New("private-marker"), tc.err), &trace)
		p := s.text()
		text := p.heading + p.body + p.description + p.footer
		assertSafe(t, text)
		if !strings.Contains(text, "旧版 Full 已在线") || !strings.Contains(text, tc.detail) || strings.Contains(text, "UPD") || strings.Contains(text, "独立控制台") ||
			!s.canCheck() || s.moreAvailable() || s.needsConsent() || s.updateAllowed() || !strings.HasPrefix(p.next, "关闭") {
			t.Fatalf("wrong result for %s: %s", tc.key, text)
		}
		if action, done := s.next(); action != "" || !done || len(trace) != 2 || trace[0].step != stepFailed ||
			!strings.Contains(trace[0].detail, tc.key) || trace[1].step != stepOriginalVerified {
			t.Fatal("result page can write, or did not log fixed reason")
		}
		var report diagnosticLog
		report.history(trace)
		view := report.view(time.Now())
		assertSafe(t, view.text)
		if !strings.Contains(view.headline, "旧版 Full 在线") || strings.Contains(view.headline, "未确认完成") ||
			!strings.Contains(view.text, updateExplanation(tc.err)) || !strings.Contains(view.text, "与更新前一致") {
			t.Fatal("diagnostic did not separate cause from recovery")
		}
		report.fail("NEW", "新检查没有通过。", errIdentity)
		if !strings.Contains(report.view(time.Now()).headline, "NEW") {
			t.Fatal("verified outcome hid a new inspection failure")
		}
		unknown := unknownUpdateResult(errors.Join(tc.err, errors.New("private-marker")), &trace)
		assertSafe(t, unknown)
		var later diagnosticLog
		later.history(trace)
		if !strings.Contains(unknown, updateExplanation(tc.err)) || !strings.Contains(unknown, unverifiedUpdate) ||
			strings.Contains(unknown, "UPD") || strings.Contains(unknown, "已在线") || strings.Contains(unknown, "随后已确认") ||
			!strings.Contains(later.view(time.Now()).headline, "未确认完成") {
			t.Fatal("another attempt inherited a successful recheck")
		}
	}
	var trace attemptTrace
	if originalResult(errUpdateDeclined, &trace).page != originalOnlineStep || len(trace) != 0 {
		t.Fatal("ordinary cancellation became an installation error")
	}
	if strings.Contains(unverifiedUpdate, "已在线") || strings.Contains(unverifiedUpdate, "可以继续") {
		t.Fatal("unknown outcome promised connectivity")
	}
	if note := unknownUpdateResult(errUpdateDeclined, nil); !strings.Contains(note, "未收到保留新版的确认") || !strings.Contains(note, unverifiedUpdate) {
		t.Fatal("declining an update cannot prove a completed rollback")
	}
	assertSafe(t, originalResult(managedProblem("private-marker"), nil).finding)
}

func TestMaintenanceRevisionBoundToOperation(t *testing.T) {
	base := windowsfull.TrialPaths{FullDir: filepath.Join(t.TempDir(), "Full")}
	old, next := base.CollectorMaintenance(), base.Maintenance()
	var absent windowsfull.TrialPaths
	if old == next || old.UsesMaintenance() || !next.UsesMaintenance() || old.MaintenanceVault() != next.MaintenanceVault() || filepath.Base(filepath.Dir(old.Recovery)) != "Tailnet Observer Maintenance 25h" {
		t.Fatal("operator or writer lock changed unexpectedly")
	}
	for _, action := range []string{"managed-check", "managed-start", "managed-rollback", "managed-confirm"} {
		if slot, err := maintenanceSlot(base, action, "present", "missing", absent); err != nil || slot != next {
			t.Fatal("previous operator allowed for new trial", action)
		}
	}
	for _, tc := range []struct {
		action, old, current string
		config, want         windowsfull.TrialPaths
	}{
		{"managed-current", "present", "missing", absent, old},
		{"managed-recover", "present", "missing", absent, old},
		{"managed-recover", "missing", "present", absent, next},
		{"managed-recover", "present", "present", old, old},
		{"managed-recover", "present", "present", next, next},
		{"managed-recover", "present", "present", absent, absent},
		{"managed-recover", "present", "missing", next, absent},
		{"managed-recover", "missing", "present", old, absent},
		{"managed-recover", "present", "present", base.RefreshSlot(), absent},
		{"managed-recover", "missing", "missing", absent, absent},
		{"managed-recover", "present", "unknown", absent, absent},
		{"other", "present", "missing", absent, absent},
	} {
		slot, err := maintenanceSlot(base, tc.action, tc.old, tc.current, tc.config)
		if slot != tc.want || (err != nil) != (tc.want == absent) {
			t.Fatalf("unexpected choice for %s, old=%s current=%s", tc.action, tc.old, tc.current)
		}
	}
}
