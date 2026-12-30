package history

import (
	"context"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Signals are intentionally not a wire format. Only the diagnostic layer
// projects times and closed-vocabulary evidence for the current direction.
type Signals struct {
	Alert    *AlertEvidence
	Fallback *SustainedFallback
	Inbound  *IncomingProof
}

type SustainedFallback struct {
	Direct, FirstRelay, LastRelay time.Time
}

type IncomingProof struct {
	Start, End time.Time
	Heartbeat  bool
}

const (
	DiagnosticFrames   = 12
	DiagnosticLookback = 5 * time.Minute
)

func liveEvidence(s Sample, now time.Time) bool {
	return s.Counters != nil && s.CoreSource != "" && !s.GapBefore && !s.EventGap &&
		!s.Received.After(now) && !s.At.After(now) && s.Received.Sub(s.At).Abs() <= MaxLead &&
		!s.At.Before(now.Add(-DiagnosticLookback)) && s.Kind.known() && s.evidence(s.At) == s.Kind
}

// Require both observed paths and real packets. One path selection or a
// home-region change cannot establish that this link carried traffic.
func carried(a, b Sample, path Kind) bool {
	found := false
	for i, k := range protocol.CorePaths() {
		x, y := a.Counters.Paths[i], b.Counters.Paths[i]
		d := protocol.ComputeCounterDelta(true, x.TxBytes, x.RxBytes, x.TxPackets, x.RxPackets,
			y.TxBytes, y.RxBytes, y.TxPackets, y.RxPackets)
		if d.ResetDetected {
			return false
		}
		if Kind(k) == path && (d.DeltaTxBytes > 0 && d.DeltaTxPackets > 0 || d.DeltaRxBytes > 0 && d.DeltaRxPackets > 0) {
			found = true
		}
	}
	return found
}

// DirectionSignals never extrapolates to now. It accepts a contiguous
// suffix only, ending at the exact frame displayed by the caller.
func DirectionSignals(ctx context.Context, samples []Sample, at, now time.Time) (Signals, error) {
	out := Signals{}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	n := len(samples)
	if n < 2 || n > DiagnosticFrames || at.IsZero() || at.After(now) || now.Sub(at) >= Lifetime || !samples[n-1].At.Equal(at) {
		return out, nil
	}
	for i := 1; i < n; i++ {
		if !samples[i].At.After(samples[i-1].At) {
			return out, nil
		}
	}
	last, prev := samples[n-1], samples[n-2]
	if !liveEvidence(last, now) || !liveEvidence(prev, now) {
		return out, nil
	}
	if _, ok := continuous(prev, last); !ok {
		return out, nil
	}
	// A settled sequence position alone can predate the sample. Insist
	// on a fresh nonzero receive delta in that very same interval too.
	if p := last.Counters.Passive; p != nil && p.Valid() && p.EndsAt(last.OffsetNS) && !p.Limited && p.SinceNS == prev.OffsetNS &&
		(p.Positions > p.Missing || len(p.RTTUS) > 0) {
		t, e := LatestTraffic(ctx, prev, last)
		if e != nil {
			return out, e
		}
		if t != nil && t.RxBytes > 0 && t.RxPackets > 0 {
			out.Inbound = &IncomingProof{Start: prev.At, End: last.At, Heartbeat: len(p.RTTUS) > 0}
		}
	}
	if n < 4 || last.Kind != DERP {
		return out, nil
	}
	// Walk back through stable, active, measured relay intervals. The
	// report carries only sampled boundaries, never an invented switch time.
	first := n - 1
	for first > 0 && samples[first-1].Kind == DERP {
		a, b := samples[first-1], samples[first]
		if _, ok := continuous(a, b); !ok || !liveEvidence(a, now) || b.Counters.Changes != 0 ||
			!b.Observed.After(a.Observed) || !carried(a, b, DERP) {
			return out, nil
		}
		first--
	}
	if first < 2 {
		return out, nil
	}
	a, b, c := samples[first-2], samples[first-1], samples[first]
	elapsed, err := protocol.SessionDuration(c.OffsetNS, last.OffsetNS)
	if err != nil || elapsed < 30*time.Second || last.At.Sub(c.At) < 30*time.Second || last.Observed.Sub(c.Observed) < 30*time.Second ||
		!liveEvidence(a, now) || !liveEvidence(b, now) || !a.Kind.direct() || a.Kind != b.Kind ||
		!b.Observed.After(a.Observed) || !c.Observed.After(b.Observed) || b.Counters.Changes != 0 || c.Counters.Changes != 1 {
		return out, nil
	}
	if _, ok := continuous(a, b); !ok || !carried(a, b, b.Kind) {
		return out, nil
	}
	if _, ok := continuous(b, c); !ok {
		return out, nil
	}
	// A counter rollback in the transition frame invalidates both sides.
	if delta, e := LatestTraffic(ctx, b, c); e != nil || delta == nil {
		return out, e
	}
	out.Fallback = &SustainedFallback{Direct: b.At, FirstRelay: c.At, LastRelay: last.At}
	return out, nil
}
