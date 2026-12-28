package linkcheck

import (
	"context"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Selection is a private continuity witness and must not be exported in the
// report. A missing or changing selection suppresses the path-specific clue.
type Selection struct {
	Source             string
	Generation, Cursor uint64
	Path               protocol.PathType
}

type Task struct {
	Permit func(context.Context) bool
	Verify func(context.Context) (Selection, bool)
	Send   func(context.Context, int) Echo
	Lookup func(context.Context) DNS // nil unless separately approved
}

func stop(ctx context.Context) Report {
	if ctx.Err() == context.DeadlineExceeded {
		return Refused(Expired)
	}
	if ctx.Err() != nil {
		return Refused(Canceled)
	}
	return Refused(Unavailable)
}

// Run accepts a time-limited reservation from the shared local ledger.
// Operations are sequential. A changed endpoint or revoked local grant
// invalidates even a valid reply from the previous identity.
func Run(parent context.Context, expires time.Time, t Task) Report {
	started := time.Now()
	if t.Permit == nil || t.Verify == nil || t.Send == nil || expires.After(started.Add(MaxRun)) {
		return Refused(Unavailable)
	}
	ctx, cancel := context.WithDeadline(parent, expires)
	defer cancel()
	permitted := func() bool { return ctx.Err() == nil && t.Permit(ctx) && ctx.Err() == nil }
	var previous Selection
	stable := true
	check := func() bool {
		if !permitted() {
			return false
		}
		p, ok := t.Verify(ctx)
		if !ok || !permitted() {
			return false
		}
		if previous.Source != "" && previous != p || p.Source == "" || p.Generation == 0 || !p.Path.IsCorePath() {
			stable = false
		}
		previous = p
		return true
	}
	if !check() {
		return stop(ctx)
	}
	r := Report{Method: Version, Status: Complete, Started: started.UTC().UnixMilli(), Path: protocol.PathTypeUnknown, DNS: DNS{Status: NotChecked}}
	for i := 0; i < Count; i++ {
		if !permitted() {
			return stop(ctx)
		}
		call, done := context.WithTimeout(ctx, 3*time.Second)
		sample := t.Send(call, Size(i))
		err := call.Err()
		done()
		if err != nil || !sample.Valid(i) || !check() {
			return stop(ctx)
		}
		r.Echoes = append(r.Echoes, sample)
	}
	if stable {
		r.Path = previous.Path
	}
	if t.Lookup != nil {
		if !permitted() {
			return stop(ctx)
		}
		call, done := context.WithTimeout(ctx, 1500*time.Millisecond)
		r.DNS = t.Lookup(call)
		if call.Err() != nil {
			r.DNS = DNS{Status: NoAnswer}
		}
		done()
		if !check() {
			return stop(ctx)
		}
	}
	ended := time.Now()
	r.Ended = ended.UTC().UnixMilli()
	if (ended.UTC().Sub(started.UTC())-ended.Sub(started)).Abs() > 100*time.Millisecond ||
		!r.Valid(t.Lookup != nil) || !permitted() {
		return stop(ctx)
	}
	return r
}
