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
