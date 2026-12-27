package runner

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

func trial() (d.Report, d.Plan) {
	r := d.Report{Node: "lab", Version: d.Version, Revision: d.Hash("fixed"), State: "running", Endpoint: "100.64.0.2:33433", Since: 100, Counters: &d.Counters{}, Checked: 110}
	b := d.Binding{Draft: d.Draft{Node: r.Node, Action: "stop", Revision: r.Revision}, Version: d.Version, ID: strings.Repeat("1", 32), Issued: 100, Expires: 700}
	return r, d.Plan{Binding: b, Digest: d.Hash(b), Approved: 110, Deadline: 410, Phase: "approved"}
}
func TestRunnerRecovery(t *testing.T) {
	for _, mode := range []string{"healthy-but-lost", "expired-confirmation", "earlier-clock", "receipt", "other-command", "changed", "unverified", "store"} {
		t.Run(mode, func(t *testing.T) {
			r, p := trial()
			saved := Journal{Enabled: true}
			write := func(ctx context.Context, j Journal) error {
				if mode == "store" {
					return errors.New("full")
				}
				saved = j
				return nil
			}
			g := Guard{journal: saved, persist: write}
			enabled, last, e := g.Step(t.Context(), 111, r, d.Task{Plan: &p})
			if mode == "store" {
				if e == nil || !enabled || saved.Trial != nil {
					t.Fatal("transition before journal")
				}
				return
			}
			if enabled || e != nil || last == nil || last.Phase != "awaiting_commit" || saved.Trial == nil {
				t.Fatal("unprotected change")
			}
			restart := Guard{journal: saved, persist: write}
			r.State = "stopped"
			r.Counters = nil
			r.Checked = 120
			confirm := p
			confirm.Phase = "confirming"
			now := int64(410)
			var task d.Task
			switch mode {
			case "other-command":
				confirm.Deadline++
				if _, _, e := restart.Step(t.Context(), 120, r, d.Task{Plan: &confirm}); e == nil {
					t.Fatal("changed confirmation")
				}
			case "expired-confirmation":
				task.Plan = &confirm
			case "earlier-clock":
				now = 90
			case "changed":
				r.Revision = d.Hash("different")
				now = 121
			case "unverified":
				r.State = "unverified"
				now = 121
			case "receipt":
				now = 120
				task.Plan = &confirm
			}
			enabled, last, e = restart.Step(t.Context(), now, r, task)
			if e != nil || last == nil || saved.Trial != nil {
				t.Fatalf("unresolved trial %+v %v", last, e)
			}
			if mode == "receipt" {
				if enabled || last.Phase != "completed" {
					t.Fatal("commit failed")
				}
				if _, _, e := restart.Step(t.Context(), 122, r, task); e == nil {
					t.Fatal("confirmation replay")
				}
				if on, _, e := restart.Step(t.Context(), 500, r, d.Task{}); e != nil || on {
					t.Fatal("committed action rolled back")
				}
			} else if !enabled || last.Phase != "rolled_back" {
				t.Fatal("missing rollback")
			}
		})
	}
}
func TestTaskWhitelistAndTarget(t *testing.T) {
	r, p := trial()
	for _, edit := range []func(*d.Plan){func(p *d.Plan) { p.Node = "other" }, func(p *d.Plan) { p.Action = "exec" }, func(p *d.Plan) { p.Revision = d.Hash("other") }, func(p *d.Plan) { p.Phase = "awaiting_approval" }} {
		copy := p
		edit(&copy)
		copy.Digest = d.Hash(copy.Binding)
		called := false
		e := Cycle(t.Context(), r.Node, func() time.Time { return time.Unix(120, 0) }, func(ctx context.Context, x d.Task) (d.Poll, error) {
			if x.Plan != nil {
				called = true
			}
			return d.Poll{Report: r}, nil
		}, func(ctx context.Context, r d.Poll) (d.Task, error) { return d.Task{Plan: &copy}, nil })
		if e == nil || called {
			t.Fatal("runner accepted out-of-scope request")
		}
	}
}
