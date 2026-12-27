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
	mu      sync.Mutex
	journal Journal
	persist func(context.Context, Journal) error
}

func OpenGuard(path string, enabled bool) (*Guard, error) {
	g := &Guard{persist: func(ctx context.Context, j Journal) error { return derpipc.Save(ctx, path, j) }}
	if err := derpipc.Load(path, &g.journal); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		g.journal = Journal{Enabled: enabled}
	}
	j := g.journal
	if j.HighWater < 0 || j.Last != nil && (!d.ID(j.Last.ID) || !d.Digest(j.Last.Digest)) {
		return nil, derpipc.ErrDenied
	}
	if p := j.Trial; p != nil && (!p.Valid() || !d.Changes(p.Action) || p.Phase != "approved" || p.Issued != j.HighWater || j.Last == nil || j.Last.Phase != "awaiting_commit" || !j.Last.Matches(*p) || j.Enabled != (p.Action == "stop")) {
		return nil, derpipc.ErrDenied
	}
	return g, nil
}

func (g *Guard) store(ctx context.Context, j Journal) error {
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
	j := g.journal
	if !report.Valid() {
		return j.Enabled, j.Last, derpipc.ErrDenied
	}
	if p := j.Trial; p != nil {
		if p.Revision != report.Revision || p.Node != report.Node || !p.Live(now) || report.State == "conflict" || report.State == "unverified" || report.State == "login" {
			back := p.Result("rolled_back")
			j.Trial = nil
			j.Last = &back
			return j.Enabled, j.Last, g.store(ctx, j)
		}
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
