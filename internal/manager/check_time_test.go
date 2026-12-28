package manager

import (
	"testing"
	"time"

	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

// Reconnecting to the manager is not evidence of a fresh service check.
// An old observation must not finish a disputed action or release its lock.
func TestManagerNeedsCurrentRelayCheck(t *testing.T) {
	for _, end := range []string{"rolled_back", "completed", "failed", "missing"} {
		t.Run(end, func(t *testing.T) {
			ctx := t.Context()
			m, clock, base := harness(t)
			p := proposal(t, m, base, "stop")
			decide := func(action string) {
				t.Helper()
				if _, err := m.Decide(ctx, d.Decision{ID: p.ID, Digest: p.Digest, Action: action}); err != nil {
					t.Fatal(err)
				}
			}
			decide("approve")
			p = m.View().Data.Plans[0]
			stopped := base
			stopped.State, stopped.Since, stopped.Counters = "stopped", 0, nil
			tentative := p.Result("awaiting_commit")
			if next, err := m.Poll(ctx, base.Node, d.Poll{Report: stopped, Last: &tentative}); err != nil || next != nil {
				t.Fatal("trial was not acknowledged")
			}
			waiting, final := "rollback_pending", end
			report := base
			if end == "completed" {
				decide("commit")
				waiting, report = "reconciling", stopped
			}
			last := p.Result(end)
			in := d.Poll{Report: report, Last: &last}
			if end == "missing" {
				final, in.Last = "failed", nil
			}
			*clock = p.Deadline + int64(d.Fresh/time.Second)
			expect := func(checked int64, phase string) {
				t.Helper()
				in.Report.Checked = checked
				if next, err := m.Poll(ctx, base.Node, in); err != nil || next != nil {
					t.Fatal("unexpected task or poll failure", err)
				}
				s := m.View()
				if got := s.Data.Plans[0]; got.Phase != phase || got.Deadline != p.Deadline {
					t.Fatalf("check %d advanced to %q, expected %q with original deadline", checked, got.Phase, phase)
				}
			}
			for _, checked := range []int64{p.Deadline, 0, p.Approved - 1, *clock + 6} {
				expect(checked, waiting)
			}
			expect(*clock, final)
			v := m.View()
			if v.active(base.Node) != nil || v.Audit[len(v.Audit)-1].Phase != final {
				t.Fatal("did not reconcile after a current observation")
			}
		})
	}
}

// A recent check may still predate the approval it purports to verify.
func TestRelayCheckMustFollowApproval(t *testing.T) {
	m, clock, r := harness(t)
	p := proposal(t, m, r, "stop")
	*clock++
	ctx := t.Context()
	if _, err := m.Decide(ctx, d.Decision{Action: "approve", ID: p.ID, Digest: p.Digest}); err != nil {
		t.Fatal(err)
	}
	last := p.Result("rolled_back")
	observe := func(phase string) {
		t.Helper()
		next, err := m.Poll(ctx, r.Node, d.Poll{Report: r, Last: &last})
		if next != nil || err != nil || m.View().Data.Plans[0].Phase != phase {
			t.Fatal("wrong observation boundary", phase)
		}
	}
	observe("approved")
	r.Checked = *clock
	observe("rolled_back")
}

func TestStaleRelayCannotAuthorize(t *testing.T) {
	for _, stage := range []string{"draft", "approve", "deliver", "apply", "healthcheck"} {
		t.Run(stage, func(t *testing.T) {
			ctx := t.Context()
			m, clock, r := harness(t)
			action := "stop"
			if stage == "healthcheck" {
				action = stage
			}
			decision := d.Decision{Action: "approve"}
			phase := "awaiting_approval"
			in := d.Poll{Report: r}
			if stage != "draft" {
				p := proposal(t, m, r, action)
				decision.ID, decision.Digest = p.ID, p.Digest
				if stage != "approve" {
					if _, err := m.Decide(ctx, decision); err != nil {
						t.Fatal(err)
					}
					phase = "approved"
				}
				switch stage {
				case "healthcheck":
					last := p.Result("completed")
					in.Last = &last
				case "apply":
					in.Report.State, in.Report.Since, in.Report.Counters = "stopped", 0, nil
					last := p.Result("awaiting_commit")
					in.Last = &last
				}
			}
			*clock += int64(d.Fresh / time.Second)
			task, err := m.Poll(ctx, r.Node, in)
			if err != nil || task != nil {
				t.Fatal("stale status delivered a task or broke the heartbeat")
			}
			if stage == "draft" {
				if _, err := m.Draft(ctx, d.Draft{Node: r.Node, Revision: r.Revision, Action: action}); err == nil {
					t.Fatal("fresh heartbeat granted authority on a stale measurement")
				}
			} else {
				if stage == "approve" {
					if _, err := m.Decide(ctx, decision); err == nil {
						t.Fatal("approved on a stale measurement")
					}
				}
				if s := m.View(); s.Data.Plans[0].Phase != phase || s.node(r.Node).Seen != *clock {
					t.Fatal("stale observation advanced the plan or hid the heartbeat")
				}
			}
		})
	}
}
