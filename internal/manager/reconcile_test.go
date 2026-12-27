package manager

import (
	"testing"
	"time"

	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

func TestLateOrMissingReceipts(t *testing.T) {
	for _, mode := range []string{"never-delivered", "lost-commit-reply", "lost-commit-request", "unavailable", "not-approved-for-commit"} {
		t.Run(mode, func(t *testing.T) {
			m, now, r := harness(t)
			p := proposal(t, m, r, "stop")
			decide := func(action string) {
				t.Helper()
				if _, err := m.Decide(t.Context(), d.Decision{Action: action, ID: p.ID, Digest: p.Digest}); err != nil {
					t.Fatal(err)
				}
			}
			decide("approve")
			observe := func(report d.Report, last string) {
				t.Helper()
				in := d.Poll{Report: report}
				if last != "" {
					v := p.Result(last)
					in.Last = &v
				}
				if task, err := m.Poll(t.Context(), report.Node, in); err != nil || task != nil {
					t.Fatal("unexpected delivery", err)
				}
			}
			expect := func(phase string) {
				t.Helper()
				if actual := m.View().Data.Plans[0].Phase; actual != phase {
					t.Fatalf("got %s, want %s", actual, phase)
				}
			}
			changed := r
			changed.State = "stopped"
			changed.Counters = nil
			if mode != "never-delivered" {
				observe(changed, "awaiting_commit")
				expect("awaiting_commit")
				if mode != "not-approved-for-commit" {
					decide("commit")
				}
			}
			*now += int64(d.ConfirmationWindow/time.Second) + 1
			if mode == "never-delivered" {
				observe(r, "")
				expect("rollback_pending")
				r.Checked = *now
				observe(r, "")
				expect("failed")
				proposal(t, m, r, "healthcheck")
				return
			}
			r.Checked = *now
			changed.Checked = *now
			if mode == "not-approved-for-commit" {
				observe(changed, "completed")
				expect("rollback_pending")
				observe(r, "rolled_back")
				expect("rolled_back")
				return
			}
			expect("reconciling")
			if mode == "unavailable" {
				observe(d.Report{Node: r.Node, Version: r.Version, Revision: d.Hash("unavailable"), State: "unavailable"}, "")
			}
			observe(changed, "")
			expect("reconciling")
			if mode == "lost-commit-request" {
				observe(r, "rolled_back")
				expect("rolled_back")
			} else {
				observe(changed, "completed")
				expect("completed")
			}
		})
	}
}
