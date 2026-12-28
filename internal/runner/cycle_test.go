package runner

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/derpipc"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

// Simulate a partition on each side of a durable write, including the
// case where the stop was applied but the manager never saw its receipt.
func TestCycleControlAndDeliveryFailures(t *testing.T) {
	for _, mode := range []string{"stop", "repeat", "lost-result", "invalid-result", "wrong-node", "wrong-revision", "failure", "approver-down", "unavailable", "cancel", "invalid-name", "invalid-data"} {
		t.Run(mode, func(t *testing.T) {
			r, plan := trial()
			journal := Journal{Enabled: true}
			g := Guard{journal: journal, persist: func(ctx context.Context, j Journal) error { journal = j; return ctx.Err() }}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			n := int64(115)
			calls, pulls := 0, 0
			lost := errors.New("connection unavailable")
			now := func() time.Time { return time.Unix(n, 0) }
			ctl := func(ctx context.Context, task d.Task) (d.Poll, error) {
				calls++
				if mode == "unavailable" || mode == "cancel" {
					if mode == "cancel" {
						cancel()
						return d.Poll{}, ctx.Err()
					}
					return d.Poll{}, lost
				}
				if mode == "invalid-data" {
					return d.Poll{}, nil
				}
				if task.Plan != nil && mode == "failure" {
					return d.Poll{}, lost
				}
				enabled, last, err := g.Step(ctx, n, r, task)
				r.Checked = n
				if !enabled {
					r.State = "stopped"
					r.Counters = nil
				}
				if task.Plan != nil && mode == "invalid-result" {
					last = nil
				}
				if task.Plan != nil && mode == "wrong-node" {
					r.Node = "another"
				}
				return d.Poll{Report: r, Last: last}, err
			}
			pull := func(ctx context.Context, in d.Poll) (d.Task, error) {
				pulls++
				if mode == "cancel" {
					return d.Task{}, ctx.Err()
				}
				if mode == "unavailable" {
					if in.Report.State != "unavailable" || in.Report.Counters != nil || in.Report.Checked != 0 {
						t.Fatal("invented service status")
					}
					return d.Task{}, nil
				}
				if mode == "approver-down" || mode == "lost-result" && pulls == 2 {
					return d.Task{}, lost
				}
				if mode == "wrong-revision" {
					p := plan
					p.Revision = d.Hash("another")
					p.Digest = d.Hash(p.Binding)
					return d.Task{Plan: &p}, nil
				}
				return d.Task{Plan: &plan}, nil
			}
			node := r.Node
			if mode == "invalid-name" {
				node = "localhost:1"
			}
			err := Cycle(ctx, node, now, ctl, pull)
			switch mode {
			case "stop", "repeat", "lost-result", "invalid-result", "wrong-node":
				if mode == "stop" || mode == "repeat" {
					if err != nil {
						t.Fatal(err)
					}
				} else if err == nil {
					t.Fatal("unconfirmed receipt reported success")
				}
				if journal.Trial == nil || journal.Last.Phase != "awaiting_commit" || journal.desired() {
					t.Fatal("no active trial")
				}
				if mode == "repeat" {
					n++
					if err := Cycle(ctx, node, now, ctl, pull); err != nil || journal.Trial.Deadline != plan.Deadline {
						t.Fatal("retry extended trial")
					}
				}
				// Rehydrate without contacting the manager, then run the relay watchdog.
				restarted := Guard{journal: journal, persist: g.persist}
				enabled, last, e := restarted.Step(ctx, plan.Deadline, r, d.Task{})
				if e != nil || !enabled || last == nil || last.Phase != "rolled_back" || journal.Trial != nil {
					t.Fatal("lost automatic rollback")
				}
			default:
				if err == nil || journal.Trial != nil || !journal.desired() {
					t.Fatal("unauthorized transition")
				}
				if mode == "invalid-name" && calls != 0 || mode == "invalid-data" && pulls != 0 {
					t.Fatal("invalid data crossed trust boundary")
				}
				if mode == "cancel" && !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				if mode == "wrong-revision" && !errors.Is(err, derpipc.ErrDenied) {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestRunnerRejectsInvalidNameBeforeIO(t *testing.T) {
	if err := Run(t.Context(), "wrong name", nil, nil); !errors.Is(err, derpipc.ErrDenied) {
		t.Fatal("unexpected runner startup", err)
	}
}

// The local watchdog can fail a rollback write before the next pull.
// A healthy socket on the next cycle is not a durable recovery receipt.
func TestCycleRollbackBeforeDelivery(t *testing.T) {
	ctx := t.Context()
	base, p := trial()
	n := int64(111)
	now := func() time.Time { return time.Unix(n, 0) }
	store := Journal{Enabled: true}
	refused := errors.New("write refused")
	broken := false
	g := Guard{journal: store, persist: func(ctx context.Context, j Journal) error {
		if broken {
			return refused
		}
		store = j
		return ctx.Err()
	}}
	if on, _, err := g.Step(ctx, n, base, d.Task{Plan: &p}); err != nil || on {
		t.Fatal("no stop trial")
	}
	broken = true
	n++
	conflict := base
	conflict.Checked, conflict.State, conflict.Counters = n, "conflict", nil
	if on, _, err := g.Step(ctx, n, conflict, d.Task{}); !on || !errors.Is(err, refused) {
		t.Fatal("the watchdog did not request the previous state")
	}

	confirm := p
	confirm.Phase = "confirming"
	calls := 0
	ctl := func(ctx context.Context, task d.Task) (d.Poll, error) {
		calls++
		r := base
		r.Checked = n
		on, last, err := g.Step(ctx, n, r, task)
		if !on || task.Plan != nil {
			t.Fatal("repeated a stop or accepted a confirmation on an unhealthy cycle")
		}
		return d.Poll{Report: r, Last: last}, err
	}
	var reports []d.Poll
	pull := func(_ context.Context, in d.Poll) (d.Task, error) {
		reports = append(reports, in)
		if broken {
			return d.Task{Plan: &confirm}, nil
		}
		return d.Task{}, nil
	}
	for range 2 {
		n++
		if err := Cycle(ctx, base.Node, now, ctl, pull); !errors.Is(err, refused) {
			t.Fatal("lost the journal failure")
		}
	}
	if len(reports) != 2 || calls != 2 || store.Trial == nil {
		t.Fatal("failed checks produced extra actions or hid the old trial")
	}
	for _, in := range reports {
		if in.Last != nil || in.Report.State != "unavailable" || in.Report.Node != base.Node ||
			in.Report.Counters != nil || in.Report.Checked != 0 || in.Report.Since != 0 {
			t.Fatal("reported uncommitted recovery to manager")
		}
	}
	broken = false
	n++
	if err := Cycle(ctx, base.Node, now, ctl, pull); err != nil || len(reports) != 3 || calls != 3 {
		t.Fatal("journal recovery did not reach the next poll")
	}
	got := reports[2]
	if got.Report.State != "running" || got.Report.Checked != n || got.Report.Revision != p.Revision ||
		got.Last == nil || got.Last.Phase != "rolled_back" || !got.Last.Matches(p) || store.Trial != nil ||
		store.Last == nil || *got.Last != *store.Last {
		t.Fatal("missing durable rollback and fresh baseline")
	}
}
