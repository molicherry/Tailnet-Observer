package diagnostics

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Direction is a server-side selection. Core is a verified network core
// identity, never an IP address, hostname or an agent-provided alias.
type Direction struct {
	Tailnet, Node, Core, Peer string
}

type Session struct {
	Agent, Instance, ID string
}

type Binding struct {
	Direction
	Session
	Mode protocol.AgentMode
}

type Window struct {
	Direction
	Start, End time.Time
	// The reader supplies sessions verified for this exact core and window.
	Authorized map[Session]protocol.AgentMode
}

func (w Window) accepts(b Binding, at time.Time) bool {
	return w.Tailnet != "" && w.Node != "" && w.Core != "" && w.Peer != "" && w.Node != w.Peer && w.Direction == b.Direction &&
		b.Agent != "" && b.Instance != "" && b.ID != "" && b.Mode.IsValid() && w.Authorized[b.Session] == b.Mode &&
		!w.Start.IsZero() && w.End.After(w.Start) && !at.Before(w.Start) && !at.After(w.End)
}

type Reading struct {
	Binding
	Sample protocol.CollectorSample
}

type Selection struct {
	Primary  *protocol.CollectorSample
	Outcome  protocol.ArbitrationOutcome
	Evidence []protocol.CollectorSample
}

// CurrentPath gates the live projection and all competing path candidates.
// Probes, configuration and inference cannot establish an observed data path.
func CurrentPath(p protocol.CollectorSample) bool {
	return p.ValidWindow && p.Freshness == protocol.FreshnessFresh && p.Mode.IsValid() &&
		p.Source == protocol.SourceObserved && p.PathType.IsValid() && p.PathType != protocol.PathTypeUnknown &&
		!p.ObservedAt.IsZero() && p.AgentID != ""
}

func priority(m protocol.AgentMode) int {
	if m == protocol.AgentModeFull || m == protocol.AgentModeEmbedded {
		return 1
	}
	return 0
}

// SelectPath keeps distinct evidence even in a tie. The stable order makes
// late/replayed input deterministic. A newer sample supersedes earlier
// samples from the same collector but does not conceal another source.
func (w Window) SelectPath(readings []Reading) Selection {
	var out Selection
	for _, r := range readings {
		p := r.Sample
		if w.accepts(r.Binding, p.ObservedAt) && p.AgentID == r.Agent && p.Mode == r.Mode && CurrentPath(p) {
			out.Evidence = append(out.Evidence, p)
		}
	}
	slices.SortFunc(out.Evidence, func(a, b protocol.CollectorSample) int {
		return cmp.Or(cmp.Compare(priority(b.Mode), priority(a.Mode)), b.ObservedAt.Compare(a.ObservedAt),
			cmp.Compare(a.AgentID, b.AgentID), cmp.Compare(a.PathType, b.PathType), cmp.Compare(a.Mode, b.Mode))
	})
	latest := make(map[string]time.Time)
	for i, p := range out.Evidence {
		if t, ok := latest[p.AgentID]; ok && p.ObservedAt.Before(t) {
			continue
		}
		latest[p.AgentID] = p.ObservedAt
		if !p.Comparable {
			out.Outcome = protocol.ArbitrationConflict
			continue
		}
		if out.Primary == nil {
			out.Primary = &out.Evidence[i]
			if out.Outcome == "" {
				out.Outcome = protocol.ArbitrationSingleObserved
			}
			continue
		}
		decision := protocol.ArbitrateCollectorSamples(*out.Primary, p, w.End.Sub(w.Start))
		if decision.Outcome == protocol.ArbitrationConflict {
			out.Outcome = protocol.ArbitrationConflict
		}
		if out.Outcome != protocol.ArbitrationConflict && p.AgentID != out.Primary.AgentID {
			out.Outcome = decision.Outcome
		}
	}
	return out
}

type CounterPoint struct {
	Binding
	Key             protocol.CounterDedupKey
	At              time.Time
	Sequence, Bytes uint64
}

type Delta struct {
	Session    Session
	Start, End time.Time
	Bytes      uint64
}

type CounterResult struct {
	Intervals                   []Delta
	Conflicts, Breaks, Overlaps int
}

type candidate struct {
	Delta
	mode protocol.AgentMode
}

func order(a, b Session) int {
	return cmp.Or(cmp.Compare(a.Agent, b.Agent), cmp.Compare(a.Instance, b.Instance), cmp.Compare(a.ID, b.ID))
}

// CounterDeltas recomputes one key in event-time order. Callers must
// replace the requested window, never add it to a previous calculation.
// No summation across keys/boot generations or directions is performed.
func (w Window) CounterDeltas(ctx context.Context, key protocol.CounterDedupKey, points []CounterPoint, maxGap time.Duration) (CounterResult, error) {
	var out CounterResult
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if maxGap <= 0 || key.Validate() != nil || key.PeerID != w.Peer || key.BootGeneration == 0 || key.PathType == protocol.PathTypeUnknown ||
		(key.Layer != "overlay" && key.Layer != "underlay" && key.Layer != "magicsock") {
		return out, errors.New("invalid counter window or identity")
	}
	type id struct {
		Session
		Sequence uint64
	}
	seen := make(map[id]CounterPoint)
	bad := make(map[id]bool)
	var valid []CounterPoint
	for _, p := range points {
		if err := ctx.Err(); err != nil {
			return CounterResult{}, err
		}
		if p.Key != key || !w.accepts(p.Binding, p.At) || p.Sequence == 0 {
			continue
		}
		k := id{p.Session, p.Sequence}
		if prev, ok := seen[k]; ok {
			if !p.At.Equal(prev.At) || p.Bytes != prev.Bytes {
				bad[k] = true
			}
			continue
		}
		seen[k] = p
		valid = append(valid, p)
	}
	out.Conflicts = len(bad)
	valid = slices.DeleteFunc(valid, func(p CounterPoint) bool { return bad[id{p.Session, p.Sequence}] })
	slices.SortFunc(valid, func(a, b CounterPoint) int {
		return cmp.Or(order(a.Session, b.Session), cmp.Compare(a.Sequence, b.Sequence))
	})
	var candidates []candidate
	var high time.Time
	for i, b := range valid {
		if err := ctx.Err(); err != nil {
			return CounterResult{}, err
		}
		if i == 0 || valid[i-1].Session != b.Session {
			high = b.At
			continue
		}
		a := valid[i-1]
		forward := !a.At.Before(high) && b.At.After(a.At)
		if b.At.After(high) {
			high = b.At
		}
		if !forward || b.Sequence-a.Sequence != 1 ||
			b.At.Sub(a.At) > maxGap || b.Bytes < a.Bytes {
			out.Breaks++
			continue
		}
		candidates = append(candidates, candidate{Delta{b.Session, a.At, b.At, b.Bytes - a.Bytes}, b.Mode})
	}
	// At identical starts choose continuity first, then a core observation.
	// Drop the entire overlap: prorating a partial counter would invent bytes.
	slices.SortFunc(candidates, func(a, b candidate) int {
		return cmp.Or(a.Start.Compare(b.Start), cmp.Compare(priority(b.mode), priority(a.mode)), order(a.Session, b.Session))
	})
	for len(candidates) > 0 {
		if err := ctx.Err(); err != nil {
			return CounterResult{}, err
		}
		next := candidates[0]
		n := 1
		for n < len(candidates) && candidates[n].Start.Equal(next.Start) {
			n++
		}
		if size := len(out.Intervals); size > 0 {
			last := out.Intervals[size-1]
			if next.Start.Before(last.End) {
				out.Overlaps += n
				candidates = candidates[n:]
				continue
			}
			if next.Start.Equal(last.End) {
				for _, c := range candidates[:n] {
					if c.Session == last.Session {
						next = c
						break
					}
				}
			}
			if last.Session != next.Session {
				out.Breaks++
			}
		}
		for _, c := range candidates[:n] {
			if c.End.Equal(next.End) && c.Bytes != next.Bytes {
				out.Conflicts++
			}
		}
		out.Overlaps += n - 1
		out.Intervals = append(out.Intervals, next.Delta)
		candidates = candidates[n:]
	}
	return out, nil
}
