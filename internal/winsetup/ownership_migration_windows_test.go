//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestIndependentMigrationSelection(t *testing.T) {
	ctx := t.Context()
	payload := fstest.MapFS{"Ownership/" + release.WindowsOwnerMSI: &fstest.MapFile{Data: []byte("test")}}
	r := report(observed(preserve), nil)
	if !combineAvailable(ctx, r, payload, true) || combineAvailable(ctx, r, nil, true) || combineAvailable(ctx, r, payload, false) ||
		combineAvailable(ctx, Report{Action: resume, Original: r.Original}, payload, true) ||
		combineAvailable(ctx, Report{Action: preserve, Original: "1.104.6"}, payload, true) {
		t.Fatal("combined route not limited to eligible original products")
	}
	s := newSetupSteps(r, false, "")
	s.canAdopt = true
	nextPage(t, &s, methodStep)
	if !s.choose(preserve) {
		t.Fatal("expected migration choice")
	}
	nextPage(t, &s, reviewStep)
	if !s.canCombine() || !s.needsConsent() || !strings.Contains(s.consentText(), "卸载原版") ||
		len(s.panels()) != 2 || !strings.Contains(s.panels()[0].note, "15 分钟") || !strings.Contains(s.panels()[1].title, "卸载原版") {
		t.Fatal("missing consent and rollback information")
	}
	if out, done := s.next(); out != "" || done {
		t.Fatal("automatic opt-in")
	}
	s.acknowledged = true
	if out, done := s.next(); out != preserveAndAdopt || !done {
		t.Fatal("missing combined action")
	}
	for _, mutate := range []func(*setupSteps){
		func(s *setupSteps) { s.preview = true }, func(s *setupSteps) { s.chosen = resume }, func(s *setupSteps) { s.eligible = clean },
		func(s *setupSteps) { s.canAdopt = false }, func(s *setupSteps) { s.independent = true }, func(s *setupSteps) { s.migrated = true },
		func(s *setupSteps) { s.page = desktopStep }, func(s *setupSteps) { s.page = ownershipStep },
	} {
		n := s
		mutate(&n)
		if next, _ := n.next(); next == preserveAndAdopt || next == takeOwnership {
			t.Fatal("invalid route authorized")
		}
	}
	s.back()
	nextPage(t, &s, reviewStep)
	if s.acknowledged {
		t.Fatal("consent persisted across navigation")
	}
}

func TestIndependentMigrationReceiptBoundToOneFreshRun(t *testing.T) {
	for _, version := range []string{"1.104.7", "1.106.6"} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			a := migrationOwnership{version: version}
			i := observed(preserve)
			i.stock.FileVersion = version
			if !a.accepts(i) || a.accepts(observed(resume)) || a.accepts(observed(clean)) {
				t.Fatal("wrong route")
			}
			run := recordedRun{id: strings.Repeat("b", 32), version: version, phase: "committed"}
			p := windowsfull.TrialPaths{Private: "synthetic"}
			host := desktopHost{paths: p, migrated: true}
			proof := ownershipEvidence{run: run, host: host}
			if a.matches(proof) {
				t.Fatal("missing child response")
			}
			b := windowsfull.OwnershipReceipt(run.id, version)
			if b == "" || strings.Contains(b, run.id) {
				t.Fatal("missing or identifying receipt")
			}
			for _, out := range []string{"", b[:len(b)-1], b + b, b + "extra", "OK\n", windowsfull.OwnershipReceipt(strings.Repeat("a", 32), version)} {
				if a.receive(p, run, []byte(out)) == nil || a.matches(proof) {
					t.Fatal("invalid reply accepted")
				}
			}
			for _, bad := range []recordedRun{
				{id: run.id, phase: "restored", version: version}, {id: run.id, phase: "awaiting-business-check", version: version},
				{id: run.id, phase: "recovering", version: version}, {id: run.id, phase: "committed", version: "1.106.6-1"},
				{id: "a", phase: "committed", version: version},
			} {
				if a.receive(p, bad, []byte(b)) == nil || a.matches(proof) {
					t.Fatal("wrong record accepted")
				}
			}
			if a.receive(p, run, []byte(b)) != nil || !a.matches(proof) || a.accepts(i) || a.receive(p, run, []byte(b)) == nil {
				t.Fatal("incorrect one-shot receipt")
			}
			for _, mutate := range []func(*ownershipEvidence){
				func(x *ownershipEvidence) { x.host.migrated = false }, func(x *ownershipEvidence) { x.host.independent = true },
				func(x *ownershipEvidence) { x.host.paths.Recovery = "other" }, func(x *ownershipEvidence) { x.run.phase = "restored" },
				func(x *ownershipEvidence) { x.run.id = strings.Repeat("0", 32) }, func(x *ownershipEvidence) { x.run.version = "1.104.6" },
			} {
				changed := proof
				mutate(&changed)
				if a.matches(changed) {
					t.Fatal("reused receipt after change")
				}
			}
		})
	}
}

func TestIndependentOwnerFinishesOnlyCommittedBundle(t *testing.T) {
	const bundled = release.WindowsStock1047Version
	for _, tc := range []struct {
		name, version, fail string
		in, want            ownershipResult
		absent              bool
		wantCalls           string
	}{
		{"unchanged", bundled, "", noOwnershipChange, noOwnershipChange, false, ""},
		{"rollback", bundled, "", ownershipRolledBack, ownershipRolledBack, false, ""},
		{"lost-commit", bundled, "", ownershipUncertain, ownershipUncertain, false, ""},
		{"direct", "1.106.6", "", ownershipCommitted, ownershipCommitted, true, "independent absent"},
		{"unexpected-wrapper", "1.106.6", "", ownershipCommitted, ownershipUncertain, false, "independent absent"},
		{"unknown", "1.104.6", "", ownershipCommitted, ownershipUncertain, false, ""},
		{"preflight", bundled, "independent", ownershipCommitted, ownershipUncertain, false, "independent"},
		{"already-gone", bundled, "", ownershipCommitted, ownershipCommitted, true, "independent absent"},
		{"withdrawn", bundled, "remove", ownershipCommitted, ownershipBundlePending, false, "independent absent remove verify"},
		{"still-registered", bundled, "not-removed", ownershipCommitted, ownershipBundlePending, false, "independent absent remove verify absent"},
		{"lost-network", bundled, "verify", ownershipCommitted, ownershipUncertain, false, "independent absent remove verify"},
		{"complete", bundled, "", ownershipCommitted, ownershipCommitted, false, "independent absent remove verify absent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var calls []string
			driver := finishOwnership{
				independent: func(ctx context.Context) error {
					name := "independent"
					if len(calls) > 0 {
						name = "verify"
						if _, ok := ctx.Deadline(); !ok {
							t.Fatal("unbounded reconciliation")
						}
					}
					calls = append(calls, name)
					if tc.fail == name {
						return errIdentity
					}
					return ctx.Err()
				},
				absent: func() bool {
					calls = append(calls, "absent")
					return tc.absent || tc.fail != "not-removed" && slices.Contains(calls, "remove")
				},
				remove: func(context.Context) error {
					calls = append(calls, "remove")
					if tc.fail == "remove" {
						return errors.New("private-marker")
					}
					return nil
				},
			}
			out, e := driver.finish(t.Context(), tc.version, tc.in)
			if out != tc.want || (e == nil) != (out == ownershipCommitted) || strings.Join(calls, " ") != tc.wantCalls {
				t.Fatalf("outcome %v %v %v", out, e, calls)
			}
			if e != nil {
				assertSafe(t, ownershipAdvice(e))
			}
		})
	}
}
