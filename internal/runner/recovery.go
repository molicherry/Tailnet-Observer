package runner

import (
	"context"
	"errors"
	"os"
	"sync"

	"github.com/molicherry/Tailnet-Observer/internal/derpipc"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

// Journal belongs to the relay, not the pull process. A failed runner or
// manager cannot prevent the relay's own watchdog from undoing a trial.
type Journal struct {
	Enabled   bool      `json:"enabled"`
	Trial     *d.Plan   `json:"trial,omitempty"`
	Last      *d.Result `json:"last,omitempty"`
	HighWater int64     `json:"high_water,omitempty"`
}
type Guard struct {
	mu              sync.Mutex
	journal         Journal
	persist         func(context.Context, Journal) error
	rollbackPending bool
}

func OpenGuard(path string, enabled bool) (*Guard, error) {
	g := &Guard{persist: func(ctx context.Context, j Journal) error { return derpipc.Save(ctx, path, j) }}
	if err := derpipc.Load(path, &g.journal); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		g.journal = Journal{Enabled: enabled}
	}
	if !g.journal.valid() {
		return nil, derpipc.ErrDenied
	}
	return g, nil
}

// Initial state has no receipt. Every saved plan advances the replay
// barrier and must carry either a terminal result or the exact live trial.
func (j Journal) valid() bool {
	if j.Last == nil {
		return j.Trial == nil && j.HighWater == 0
	}
	if j.HighWater <= 0 || !d.ID(j.Last.ID) || !d.Digest(j.Last.Digest) {
		return false
	}
	switch j.Last.Phase {
	case "completed", "rolled_back", "failed":
		return j.Trial == nil
	case "awaiting_commit":
		p := j.Trial
		return p != nil && p.Valid() && d.Changes(p.Action) && p.Phase == "approved" &&
			p.Issued == j.HighWater && j.Last.Matches(*p) && j.Enabled == (p.Action == "stop")
	default:
		return false
	}
}

func (g *Guard) store(ctx context.Context, j Journal) error {
	if !j.valid() {
		return derpipc.ErrDenied
	}
	if err := g.persist(ctx, j); err != nil {
		return err
	}
	g.journal = j
	return nil
}
func (j Journal) desired() bool {
	if j.Trial != nil {
		return j.Trial.Action == "start"
	}
	return j.Enabled
}

// Step runs under the service event loop. It always returns the desired
// state, even if persisting the rollback failed. Stop or start a trial
// only after its inverse and absolute timeout are on disk.
func (g *Guard) Step(ctx context.Context, now int64, report d.Report, task d.Task) (bool, *d.Result, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	desired, receipt, err := g.step(ctx, now, report, task)
	if receipt == nil {
		return desired, nil, err
	}
	// Callers can retain or serialize the receipt after releasing the lock.
	result := *receipt
	return desired, &result, err
}

func (g *Guard) step(ctx context.Context, now int64, report d.Report, task d.Task) (bool, *d.Result, error) {
	j := g.journal
	valid := report.Valid()
	if p := j.Trial; p != nil {
		// A failed rollback write leaves the old trial in the last durable
		// journal. Do not let a later healthy poll or confirmation rearm it.
		mustRollback := !valid || p.Revision != report.Revision || p.Node != report.Node || !p.Live(now) ||
			(report.State != "running" && report.State != "stopped")
		if g.rollbackPending || mustRollback {
			back := p.Result("rolled_back")
			j.Trial = nil
			j.Last = &back
			if err := g.store(ctx, j); err != nil {
				g.rollbackPending = true
				return j.Enabled, nil, err
			}
			g.rollbackPending = false
			if !valid {
				return j.Enabled, nil, derpipc.ErrDenied
			}
			return j.Enabled, j.Last, nil
		}
	}
	if !valid {
		return j.Enabled, nil, derpipc.ErrDenied
	}
	p := task.Plan
	if p == nil {
		return j.desired(), j.Last, nil
	}
	if !p.Live(now) || p.Node != report.Node || p.Revision != report.Revision {
		return j.desired(), j.Last, derpipc.ErrDenied
	}
	if p.Phase == "confirming" {
		prior := j.Trial
		if prior == nil || prior.ID != p.ID || prior.Digest != p.Digest || prior.Approved != p.Approved || prior.Deadline != p.Deadline ||
			p.Action == "start" && report.State != "running" || p.Action == "stop" && report.State != "stopped" || report.Checked < p.Approved {
			return j.desired(), j.Last, derpipc.ErrDenied
		}
		j.Enabled = j.desired()
		j.Trial = nil
		done := p.Result("completed")
		j.Last = &done
		if err := g.store(ctx, j); err != nil {
			return g.journal.desired(), g.journal.Last, err
		}
		return j.Enabled, j.Last, nil
	}
	if j.Last != nil && j.Last.Matches(*p) {
		return j.desired(), j.Last, nil
	}
	if j.Trial != nil || p.Issued <= j.HighWater || !report.Allows(p.Action) {
		return j.desired(), j.Last, derpipc.ErrDenied
	}
	j.HighWater = p.Issued
	result := p.Result("completed")
	if d.Changes(p.Action) {
		if j.Enabled != (p.Action == "stop") {
			return j.desired(), j.Last, derpipc.ErrDenied
		}
		copy := *p
		j.Trial = &copy
		result.Phase = "awaiting_commit"
	} else if report.State != "running" && report.State != "stopped" || report.Checked < p.Approved {
		result.Phase = "failed"
	}
	j.Last = &result
	if err := g.store(ctx, j); err != nil {
		return g.journal.desired(), g.journal.Last, err
	}
	return j.desired(), j.Last, nil
}
