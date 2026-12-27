package runner

import (
	"context"
	"errors"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/derpipc"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

// The runner pulls one authorized task. It cannot invoke a command, select a
// socket or provide a destination on behalf of the manager.
type Pull func(context.Context, d.Poll) (d.Task, error)
type Control func(context.Context, d.Task) (d.Poll, error)

func localControl(ctx context.Context, t d.Task) (d.Poll, error) {
	var report d.Poll
	e := derpipc.Call(ctx, derpipc.RelaySocket, t, &report)
	return report, e
}
func LocalPull(ctx context.Context, r d.Poll) (d.Task, error) {
	var t d.Task
	e := derpipc.Call(ctx, derpipc.RunnerSocket, r, &t)
	return t, e
}
func Cycle(ctx context.Context, name string, now func() time.Time, ctl Control, pull Pull) error {
	if !d.Name(name) {
		return derpipc.ErrDenied
	}
	r, e := ctl(ctx, d.Task{})
	if e != nil {
		// Never invent a healthy relay or a zero counter when the socket vanishes.
		r = d.Poll{Report: d.Report{Node: name, Version: d.Version, State: "unavailable", Revision: d.Hash("unavailable")}}
	}
	if !r.Report.Valid() || r.Report.Node != name {
		return derpipc.ErrDenied
	}
	task, err := pull(ctx, r)
	if err != nil || e != nil || task.Plan == nil {
		return errors.Join(err, e)
	}
	p := *task.Plan
	if !p.Live(now().Unix()) || p.Node != name || p.Revision != r.Report.Revision ||
		p.Phase == "approved" && !r.Report.Allows(p.Action) && (r.Last == nil || !r.Last.Matches(p)) {
		return derpipc.ErrDenied
	}
	done, err := ctl(ctx, task)
	if err != nil || done.Last == nil || !done.Last.Matches(p) || done.Report.Node != name || !done.Report.Valid() {
		return derpipc.ErrDenied
	}
	_, err = pull(ctx, done)
	return err
}
func Run(ctx context.Context, name string, pull Pull, diagnose func(bool)) error {
	if !d.Name(name) {
		return derpipc.ErrDenied
	}
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		cycle, cancel := context.WithTimeout(ctx, 9*time.Second)
		e := Cycle(cycle, name, time.Now, localControl, pull)
		cancel()
		if ctx.Err() != nil {
			return nil
		}
		diagnose(e == nil)
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
