//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/test/testutil"
)

func TestNoImplicitServiceOwnership(t *testing.T) {
	s := setupSteps{page: ownershipStep, eligible: takeOwnership, migrated: true, canAdopt: true, acknowledged: true}
	if got, done := s.next(); got != takeOwnership || !done {
		t.Fatal("valid request lost")
	}
	for _, change := range []func(*setupSteps){
		func(s *setupSteps) { s.migrated = false }, func(s *setupSteps) { s.independent = true },
		func(s *setupSteps) { s.acknowledged = false }, func(s *setupSteps) { s.preview = true },
		func(s *setupSteps) { s.canAdopt = false }, func(s *setupSteps) { s.eligible = resume },
		func(s *setupSteps) { s.page = desktopStep }, func(s *setupSteps) { s.page = methodStep },
		func(s *setupSteps) { s.page = completeStep }, func(s *setupSteps) { s.page = progressStep },
	} {
		n := s
		change(&n)
		if got, _ := n.next(); got == takeOwnership {
			t.Fatal("granted without consent or eligibility")
		}
	}
	for _, action := range []route{"", preserve, clean, resume, recheck, details, blocked, configure, desktopOnly, traySettings, checkOwnership} {
		if action == takeOwnership || validMethod(takeOwnership) || validMethod(checkOwnership) {
			t.Fatal("implicit adoption")
		}
		if result, err := (ownershipFlow{}).transfer(t.Context(), action); result != noOwnershipChange || err == nil {
			t.Fatal("request accepted", action)
		}
	}
	for _, op := range []route{resume, clean, preserve} {
		for _, mode := range []productState{productInstalled, productUncertain} {
			i := observed(op)
			i.ownership = mode
			if i.choice() != blocked {
				t.Fatal("routing around independent ownership", op)
			}
		}
		i := observed(op)
		i.transferInProgress = true
		if i.choice() != blocked {
			t.Fatal("incomplete transaction exposed action", op)
		}
	}
	i := observed(resume)
	i.originalUnavailable = true
	if i.choice() != blocked {
		t.Fatal("cannot restore a missing official installation")
	}
}

func TestIndependentDiagnosticsDoNotOfferOriginalRecovery(t *testing.T) {
	current := observed(resume)
	current.stock.Workstation, current.stock.ServerX64 = true, false
	current.stock.Service, current.stock.Layout, current.stock.Destination = "running", "other", "present"
	current.ownership, current.originalUnavailable, current.noGuard = productInstalled, true, false
	current.recovery, current.private, current.evidence = "present", "present", journalPresent
	if !current.convertedCandidate() || cleanDesktopCandidate(current) || current.choice() != blocked {
		t.Fatal("wrong entry for a converted host")
	}
	for _, tc := range []struct {
		name     string
		verified bool
		change   func(*inspection)
	}{
		{"verified", true, nil},
		{"record only", false, nil},
		{"in progress", true, func(i *inspection) { i.transferInProgress = true }},
		{"uncertain", true, func(i *inspection) { i.ownership = productUncertain }},
		{"stock still present", true, func(i *inspection) { i.originalUnavailable = false }},
		{"missing guard", true, func(i *inspection) { i.noGuard = true }},
		{"no journal", true, func(i *inspection) { i.evidence = incomplete }},
		{"service stopped", true, func(i *inspection) { i.stock.Service = "stopped" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i := current
			if tc.change != nil {
				tc.change(&i)
			}
			r := diagnosticLog{ownedFull: tc.verified}
			r.machine(i, 26100, true)
			r.recordPhase(i, phases["committed"])
			body := r.view(time.Now()).text
			ok := tc.verified && tc.change == nil
			if ok != (r.first == nil) || strings.Contains(body, "才选择恢复") ||
				strings.Contains(body, "Observer 已接管安装") != ok || strings.Contains(body, "独立安装不再提供原版恢复") != ok {
				t.Fatal("misleading recovery instructions", body)
			}
		})
	}
	r := diagnosticLog{}
	r.recordPhase(observed(resume), phases["committed"])
	if r.first != nil || !strings.Contains(r.view(time.Now()).text, phases["committed"]) {
		t.Fatal("ordinary migration lost the recovery route")
	}
}

func TestOwnershipTransactionOutcomes(t *testing.T) {
	const complete = "prepare begin recheck remove vacant adopt verify commit close new"
	for _, tc := range []struct {
		name, fail, expect string
		result             ownershipResult
	}{
		{"success", "", complete, ownershipCommitted},
		{"review-changed", "prepare", "prepare", noOwnershipChange},
		{"another-installer", "begin", "prepare begin", noOwnershipChange},
		{"another-session", "recheck", "prepare begin recheck undo close old", ownershipRolledBack},
		{"driver-reboot", "remove", "prepare begin recheck remove undo close resume old", ownershipRolledBack},
		{"shared-service", "vacant", "prepare begin recheck remove vacant undo close resume old", ownershipRolledBack},
		{"registration", "adopt", "prepare begin recheck remove vacant adopt undo close resume old", ownershipRolledBack},
		{"identity-drift", "verify", "prepare begin recheck remove vacant adopt verify undo close resume old", ownershipRolledBack},
		{"cancel-before-begin", "cancel-prepare", "prepare", noOwnershipChange},
		{"cancel-after-removal", "cancel-remove", "prepare begin recheck remove undo close resume old", ownershipRolledBack},
		{"cancel-before-commit", "cancel-verify", "prepare begin recheck remove vacant adopt verify undo close resume old", ownershipRolledBack},
		{"lost-commit", "commit", complete, ownershipUncertain},
		{"lost-ownership", "lost", "prepare begin recheck remove close old", ownershipUncertain},
		{"rollback-failed", "verify undo", "prepare begin recheck remove vacant adopt verify undo close old", ownershipUncertain},
		{"prior-not-verified", "vacant old", "prepare begin recheck remove vacant undo close resume old", ownershipUncertain},
		{"restart-failed", "verify resume", "prepare begin recheck remove vacant adopt verify undo close resume old", ownershipUncertain},
		{"rollback-close-failed", "verify close", "prepare begin recheck remove vacant adopt verify undo close old", ownershipUncertain},
		{"final-not-verified", "new", complete, ownershipUncertain},
		{"close-failed", "close", complete, ownershipUncertain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var calls []string
			call := func(name string) error {
				calls = append(calls, name)
				if tc.fail == "cancel-"+name {
					cancel()
				}
				if slices.Contains(strings.Fields(tc.fail), name) {
					if name == "remove" {
						return installerResult(3010)
					}
					return errChanged
				}
				return nil
			}
			op := func(name string) func(context.Context) error {
				return func(context.Context) error { return call(name) }
			}
			driver := ownershipFlow{
				before: op("prepare"), start: func() error { return call("begin") }, check: op("recheck"),
				owned:  func() bool { return tc.fail != "lost" || !slices.Contains(calls, "remove") },
				remove: func() error { return call("remove") }, vacant: op("vacant"),
				adopt: func() error { return call("adopt") }, verify: op("verify"),
				end: func(commit bool) error {
					if commit {
						return call("commit")
					}
					return call("undo")
				},
				close: func() error { return call("close") },
				resume: func(c context.Context) error {
					if _, ok := c.Deadline(); !ok || c.Err() != nil {
						t.Fatal("recovery must have an independent deadline")
					}
					return call("resume")
				},
				reconcile: func(c context.Context, newOwner bool) error {
					if c.Err() != nil {
						t.Fatal("abandoned reconciliation on cancellation")
					}
					if _, ok := c.Deadline(); !ok {
						t.Fatal("unbounded reconciliation")
					}
					if newOwner {
						return call("new")
					}
					return call("old")
				},
			}
			got, err := driver.transfer(ctx, takeOwnership)
			if got != tc.result || (err == nil) != (got == ownershipCommitted) || strings.Join(calls, " ") != tc.expect {
				t.Fatalf("got %d %v, %q", got, err, calls)
			}
			if err != nil {
				assertSafe(t, ownershipAdvice(err))
			}
		})
	}
}

func TestOwnershipEvidence(t *testing.T) {
	const version = release.WindowsCoreShort
	now := time.Now()
	a := localFixture(t, version)
	b := localFixture(t, version)
	slices.Reverse(b.state.TailscaleIPs)
	if !networkPreserved(a, b, now) {
		t.Fatal("unchanged full report rejected")
	}
	for _, change := range []func(*localSample){
		func(v *localSample) { v.state.Self = nil }, func(v *localSample) { v.state.Self.ID = "different" },
		func(v *localSample) { v.state.Self.Expired = true }, func(v *localSample) { v.state.Self.UserID++ },
		func(v *localSample) { v.state.CurrentTailnet.StableID = "new-network" },
		func(v *localSample) { v.state.CurrentTailnet.MagicDNSEnabled = false },
		func(v *localSample) { v.state.TailscaleIPs = v.state.TailscaleIPs[:1] },
		func(v *localSample) { v.kernel = v.kernel[1:] }, func(v *localSample) { v.prefs.CorpDNS = true },
		func(v *localSample) { v.prefs.ForceDaemon = false }, func(v *localSample) { v.prefs.RunSSH = true },
		func(v *localSample) { v.prefs.RouteAll = true }, func(v *localSample) { v.prefs.ShieldsUp = true },
		func(v *localSample) { v.prefs.LoggedOut = true }, func(v *localSample) { v.prefs.ExitNodeID = "other" },
		func(v *localSample) { v.state.TUN = false }, func(v *localSample) { v.state.Version = "other" },
		func(v *localSample) { v.stateErr = errIdentity }, func(v *localSample) { v.prefsErr = errIdentity },
		func(v *localSample) { v.adapterErr = errIdentity },
	} {
		b := localFixture(t, version)
		change(&b)
		if networkPreserved(a, b, now) || networkPreserved(b, a, now) {
			t.Fatal("accepted changed network")
		}
	}
}

func TestOwnershipBackupEvidence(t *testing.T) {
	dir := testutil.TempDir(t)
	p := windowsfull.TrialPaths{Private: dir}
	id := strings.Repeat("1", 32)
	run := parseRecordedRun([]byte("Run " + id + "  phase=committed  original=1.106.6  automatic=true\r\n"))
	if run.id != id || run.phase != "committed" || run.version != release.WindowsCoreBase {
		t.Fatal("invalid status")
	}
	for _, suffix := range []string{"-before.bin", "-stopped.bin", ".handoff", ".closed"} {
		if proofFiles(t.Context(), p, run) != (suffix == ".closed") {
			t.Fatal("incorrect evidence before", suffix)
		}
		if err := os.WriteFile(filepath.Join(dir, id+suffix), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if proofFiles(t.Context(), p, run) {
		t.Fatal("closed handoff")
	}
	if parseRecordedRun([]byte("Run ../anything  phase=committed  original=1.106.6  automatic=true\n")).id != "" {
		t.Fatal("unsafe run identifier")
	}
}

func TestOwnerPayloadAndDiagnostics(t *testing.T) {
	key := "Ownership/" + release.WindowsOwnerMSI
	files := fstest.MapFS{key: &fstest.MapFile{Data: []byte("MSI fixture")}}
	if !hasOwnershipMSI(files) || hasOwnershipMSI(nil) {
		t.Fatal("part lookup")
	}
	files["Ownership/extra"] = &fstest.MapFile{Data: []byte("other")}
	if hasOwnershipMSI(files) {
		t.Fatal("accepted extra payload")
	}
	delete(files, "Ownership/extra")
	for _, mode := range []fs.FileMode{fs.ModeSymlink, fs.ModeDevice, fs.ModeDir} {
		files[key].Mode = mode
		if hasOwnershipMSI(files) {
			t.Fatal("nonregular payload")
		}
	}
	for _, reason := range []error{errManaged, errProduct, errHandoff, errOwnerStage, errOwnerBusy, errIdentity, errOwnership, installerExit(3010), errors.New("private-marker")} {
		assertSafe(t, ownershipAdvice(reason))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if waitOwnership(ctx, time.Minute, func(context.Context) bool { t.Fatal("probe after cancellation"); return false }) == nil {
		t.Fatal("canceled wait")
	}
}
