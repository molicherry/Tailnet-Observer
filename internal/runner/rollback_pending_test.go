package runner

import (
	"context"
	"errors"
	"sync"
	"testing"

	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

// A trial is no longer safe once a critical local check has failed. Do not
// resume it if writing the rollback fails and the next check looks healthy.
func TestTrialRollbackWriteFailure(t *testing.T) {
	for _, action := range []string{"start", "stop"} {
		for _, cause := range []string{"conflict", "unverified", "login", "unavailable", "earlier-clock", "revision", "expired"} {
			t.Run(action+"/"+cause, func(t *testing.T) {
				ctx := t.Context()
				r, p := trial()
				enabled := action == "stop"
				if !enabled {
					p.Action = action
					p.Digest = d.Hash(p.Binding)
					r.State, r.Counters = "stopped", nil
				}
				before := r
				stored := Journal{Enabled: enabled}
				unwritable := false
				disk := errors.New("journal unavailable")
				write := func(ctx context.Context, j Journal) error {
					if unwritable {
						return disk
					}
					stored = j
					return ctx.Err()
				}
				g := Guard{journal: stored, persist: write}
				on, last, err := g.Step(ctx, 111, r, d.Task{Plan: &p})
				if err != nil || on == enabled || last == nil || last.Phase != "awaiting_commit" || stored.Trial == nil {
					t.Fatal("trial did not begin")
				}
				unwritable = true
				now := int64(115)
				switch cause {
				case "earlier-clock":
					now = p.Approved - 1
				case "expired":
					now = p.Deadline
				case "revision":
					r.Revision = d.Hash("replaced")
				default:
					r.State, r.Counters = cause, nil
				}
				r.Checked = now
				on, last, err = g.Step(ctx, now, r, d.Task{})
				if !errors.Is(err, disk) || on != enabled || stored.Trial == nil {
					t.Fatal("local rollback did not start on journal failure")
				}
				if last != nil {
					t.Error("receipt published for a failed rollback write")
				}
				// Even a fresh report for the old target and a matching
				// confirmation must not cancel the pending rollback.
				after := before
				if enabled {
					after.State, after.Counters = "stopped", nil
				} else {
					after.State, after.Counters = "running", &d.Counters{}
				}
				after.Checked = 118
				confirm := p
				confirm.Phase = "confirming"
				for _, task := range []d.Task{{}, {Plan: &p}, {Plan: &confirm}} {
					on, last, err = g.Step(ctx, 118, after, task)
					if !errors.Is(err, disk) || on != enabled || last != nil || stored.Trial == nil {
						t.Fatal("trial resumed or produced a receipt before durable rollback")
					}
				}
				unwritable = false
				on, last, err = g.Step(ctx, 120, after, d.Task{Plan: &confirm})
				if err != nil || on != enabled || last == nil || !last.Matches(p) || last.Phase != "rolled_back" ||
					stored.Trial != nil || stored.Enabled != enabled || stored.HighWater != p.Issued {
					t.Fatal("a confirmation overtook the rollback or the record was not durable")
				}
				restarted := Guard{journal: stored, persist: write}
				before.Checked = 121
				on, last, err = restarted.Step(ctx, 121, before, d.Task{Plan: &p})
				if err != nil || on != enabled || last == nil || last.Phase != "rolled_back" {
					t.Fatal("old approval replayed after restart")
				}
				p.ID = "22222222222222222222222222222222"
				p.Issued++
				p.Expires++
				p.Digest = d.Hash(p.Binding)
				on, last, err = restarted.Step(ctx, 122, before, d.Task{Plan: &p})
				if err != nil || on == enabled || last == nil || !last.Matches(p) || last.Phase != "awaiting_commit" {
					t.Fatal("new independent approval blocked after recovery")
				}
			})
		}
	}
}

func TestTrialInvalidReportAndCancellation(t *testing.T) {
	r, p := trial()
	ctx := t.Context()
	stored := Journal{Enabled: true}
	g := Guard{journal: stored, persist: func(ctx context.Context, j Journal) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		stored = j
		return nil
	}}
	if on, _, err := g.Step(ctx, 111, r, d.Task{Plan: &p}); on || err != nil {
		t.Fatal("no trial")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	invalid := r
	invalid.Counters = nil
	on, last, err := g.Step(cancelled, 115, invalid, d.Task{})
	if !on || !errors.Is(err, context.Canceled) || last != nil || stored.Trial == nil {
		t.Error("cancelled rollback did not preserve the previous state")
	}
	on, last, err = g.Step(ctx, 116, r, d.Task{})
	if !on || err != nil || last == nil || !last.Matches(p) || last.Phase != "rolled_back" || stored.Trial != nil {
		t.Fatal("invalid local check did not end the trial")
	}
}

func TestTrialReceiptsDetached(t *testing.T) {
	r, p := trial()
	g := Guard{journal: Journal{Enabled: true}, persist: func(ctx context.Context, j Journal) error { return ctx.Err() }}
	_, first, err := g.Step(t.Context(), 111, r, d.Task{Plan: &p})
	if err != nil || first == nil {
		t.Fatal("failed to start")
	}
	var wg sync.WaitGroup
	var replies [12]*d.Result
	for i := range replies {
		wg.Go(func() {
			_, last, err := g.Step(t.Context(), 112, r, d.Task{})
			if err != nil || last == nil {
				t.Error("missing trial receipt")
				return
			}
			replies[i] = last
		})
	}
	wg.Wait()
	first.Phase = "completed"
	for _, reply := range replies {
		if reply == nil || reply.Phase != "awaiting_commit" {
			t.Fatal("one caller changed another caller's receipt")
		}
		reply.Phase = "failed"
	}
	_, last, err := g.Step(t.Context(), 113, r, d.Task{})
	if err != nil || last == nil || last.Phase != "awaiting_commit" {
		t.Fatal("caller changed guard state")
	}
}

func TestJournalReceiptConsistency(t *testing.T) {
	_, p := trial()
	active := p.Result("awaiting_commit")
	j := Journal{Enabled: true, HighWater: p.Issued, Last: &active, Trial: &p}
	if !j.valid() || !(Journal{Enabled: true}).valid() || !(Journal{}).valid() {
		t.Fatal("rejected valid initial or protected state")
	}
	for _, phase := range []string{"completed", "rolled_back", "failed"} {
		last := p.Result(phase)
		finished := Journal{Enabled: true, Last: &last, HighWater: p.Issued}
		if !finished.valid() {
			t.Fatalf("rejected terminal phase %s", phase)
		}
		finished.HighWater = 0
		if finished.valid() {
			t.Fatal("terminal receipt without replay protection")
		}
		finished.HighWater, finished.Trial = p.Issued, &p
		if finished.valid() {
			t.Fatal("terminal receipt for pending trial")
		}
	}
	unknown := p.Result("other")
	for i, bad := range []Journal{
		{HighWater: p.Issued},
		{HighWater: p.Issued, Last: &active},
		{HighWater: p.Issued, Last: &unknown},
		{HighWater: p.Issued, Trial: &p},
		{HighWater: p.Issued, Trial: &p, Last: &active},
		{Trial: &p, Enabled: true, Last: &active},
	} {
		if bad.valid() {
			t.Fatalf("accepted inconsistent state %d", i)
		}
	}
}
