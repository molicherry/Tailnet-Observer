// Package history projects single-direction Lite samples without extrapolating
// across missing observations, boots or sessions (ADR-0013).
package history

import (
	"context"
	"errors"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

type Kind string

const (
	Direct4       Kind = "direct_ipv4"
	Direct6       Kind = "direct_ipv6"
	DERP          Kind = "derp"
	PeerRelay     Kind = "peer_relay"
	Mixed         Kind = "mixed"
	Idle          Kind = "idle"
	Unknown       Kind = "unknown" // observed, activity cannot be established
	ActiveUnknown Kind = "active_unknown"
	Gap           Kind = "gap" // no usable pair of observations

	Window   = 24 * time.Hour
	Lifetime = time.Minute
	MaxLead  = 30 * time.Second
	// Include both boundaries even at the shortest supported 10 s cadence.
	MaxSamples      = 9216
	Week            = 7 * Window
	Retention       = 365 * Window
	MinuteRetention = 90 * Window
	MaxWeekSamples  = 64512
	MaxChanges      = 100
	maxChanges      = MaxChanges
)

func (k Kind) direct() bool { return k == Direct4 || k == Direct6 }
func (k Kind) relay() bool  { return k == DERP || k == PeerRelay }
func (k Kind) known() bool  { return k.direct() || k.relay() || k == Mixed }
func (k Kind) active() bool { return k.known() || k == ActiveUnknown }

// Sample is storage-internal evidence. Never serialize session or boot IDs.
type Sample struct {
	At, Received, Observed time.Time
	Session, Boot          string
	Sequence, OffsetNS     int64
	EventCount             int64
	CoreSource             string
	EventGap               bool
	Counters               *CounterFrame
	Kind                   Kind
	GapBefore, Omitted     bool
}

// Durations stores milliseconds. A missing key means no time was attributed
// to that state. Gap includes both edges of an incompletely observed window.
type Durations map[Kind]int64

func (d Durations) KnownMS() int64 {
	return d[Direct4] + d[Direct6] + d[DERP] + d[PeerRelay] + d[Mixed]
}

type Change struct {
	From          Kind      `json:"from"`
	To            Kind      `json:"to"`
	Previous      time.Time `json:"previous"`
	At            time.Time `json:"at"`
	ReturnAfterMS *int64    `json:"return_after_ms"`
}

type Report struct {
	Aggregated    bool                 `json:"aggregated,omitempty"`
	Start         time.Time            `json:"start"`
	End           time.Time            `json:"end"`
	Samples       int                  `json:"samples"`
	ClockLead     int                  `json:"clock_lead"`
	Excluded      int                  `json:"excluded"`
	Limited       bool                 `json:"limited"`
	Totals        Durations            `json:"totals_ms"`
	Hours         []Durations          `json:"hours_ms"`
	Minutes       []Durations          `json:"minutes_ms"`
	ChangeCount   int                  `json:"change_count"`
	Changes       []Change             `json:"changes"`
	Traffic       *TrafficReport       `json:"traffic,omitempty"`
	Probes        []ingest.ProbeFields `json:"probes,omitempty"`
	ProbeStats    *ProbeStats          `json:"probe_stats,omitempty"`
	ProbesLimited bool                 `json:"probes_limited,omitempty"`
}

// Buckets are half-open, fixed-length periods anchored to the same server
// time. Gaps are initialized in full and only reduced by supported intervals.
func buckets(n int, width time.Duration) []Durations {
	out := make([]Durations, n)
	for i := range out {
		out[i] = Durations{Gap: width.Milliseconds()}
	}
	return out
}

func place(bins []Durations, width time.Duration, end, startMS, endMS int64, k Kind) {
	step := width.Milliseconds()
	offset := end - int64(len(bins))*step
	for at := max(startMS, offset); at < endMS; {
		i := (at - offset) / step
		next := min(endMS, offset+(i+1)*step)
		bins[i][k] += next - at
		bins[i][Gap] -= next - at
		at = next
	}
}

func (s Sample) usable() bool {
	return !s.Omitted && s.Kind != "" && s.Kind != Gap && !s.Received.IsZero() &&
		s.At.Sub(s.Received) <= MaxLead && s.Sequence > 0 && s.Boot != "" && s.Session != ""
}

func (s Sample) evidence(at time.Time) Kind {
	if s.Kind.known() && !s.Observed.IsZero() && !s.Observed.After(s.At) && at.Sub(s.Observed) < Lifetime {
		return s.Kind
	}
	if s.Kind.active() {
		return ActiveUnknown
	}
	if s.Kind == Idle {
		return Idle
	}
	return Unknown
}

// Reject a wall-clock step instead of treating it as elapsed observation.
// The one-second tolerance accommodates clock slewing and timestamp precision.
func continuous(a, b Sample) (time.Duration, bool) {
	if !a.usable() || !b.usable() || b.GapBefore || a.Session != b.Session || a.Boot != b.Boot || b.Sequence-max(1, b.EventCount) != a.Sequence {
		return 0, false
	}
	if a.CoreSource != b.CoreSource || (b.CoreSource != "" && (a.Counters == nil || b.Counters == nil ||
		a.Counters.Generation == 0 || a.Counters.Generation != b.Counters.Generation)) {
		return 0, false
	}
	wall := b.At.Sub(a.At)
	mono, err := protocol.SessionDuration(a.OffsetNS, b.OffsetNS)
	if err != nil || mono <= 0 || wall <= 0 || wall >= Lifetime || mono >= Lifetime || (mono-wall).Abs() > time.Second {
		return 0, false
	}
	return mono, true
}

func interval(a, b Kind) Kind {
	if a == b {
		return a
	}
	if a.active() && b.active() {
		return ActiveUnknown
	}
	return Unknown
}

// Build requires samples ordered by original capture time, including the
// possible predecessor of the left boundary. Never advance from the last
// sample to "now". A late sample can repair adjacent pairs on the next read.
func Build(ctx context.Context, samples []Sample, now time.Time, limited bool) (Report, error) {
	return BuildWindow(ctx, samples, now.Add(-Window), now, limited, false)
}

// BuildWindow clips continuous intervals to both edges. Calendar archives
// include one succeeding sample to close the right edge, never to infer
// an outcome from a sample outside the window. Their counts are [start,end).
func BuildWindow(ctx context.Context, samples []Sample, start, end time.Time, limited, archive bool) (Report, error) {
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	// Samples, counter pairs and journal entries must be selected against
	// the exact same instants, including sub-millisecond query boundaries.
	start, end = start.UTC(), end.UTC()
	width := end.Sub(start)
	if width < time.Hour || width > Week || width%time.Hour != 0 || archive && width != time.Hour {
		return Report{}, errors.New("invalid history interval")
	}
	result := Report{Start: start, End: end, Limited: limited, Totals: Durations{},
		Hours: buckets(int(width/time.Hour), time.Hour), Minutes: buckets(60, time.Minute), Changes: []Change{}}
	var departed *Sample
	for i := range samples {
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		p := &samples[i]
		if p.At.After(end) && (!archive || i == 0 || !samples[i-1].At.Before(end)) {
			break
		}
		if p.At.Before(result.Start) {
			continue
		}
		inside := !archive || p.At.Before(end)
		if inside && p.At.After(p.Received) {
			result.ClockLead++
		}
		if inside && p.usable() {
			result.Samples++
		} else if inside && (p.Omitted || p.At.Sub(p.Received) > MaxLead) {
			result.Excluded++
		}
		if i == 0 {
			continue
		}
		a := samples[i-1]
		elapsed, ok := continuous(a, *p)
		if !ok {
			departed = nil
			continue
		}
		// Limit a monotonic duration to its observed wall-time bounds so a
		// system clock adjustment cannot double-count a millisecond.
		// Quantize only durations relative to the requested window. Moving
		// the whole window by a fraction of a millisecond must not move a
		// millisecond of coverage from one bucket to the next.
		to := p.At.Sub(start).Milliseconds()
		from := max(a.At.Sub(start).Milliseconds(), to-elapsed.Round(time.Millisecond).Milliseconds())
		before, after := a.evidence(p.At), p.evidence(p.At)
		kind := interval(before, after)
		if p.EventGap || p.Counters != nil && p.Counters.Changes > 0 {
			// A round trip through another selection can occur entirely
			// between two equal polling endpoints.
			kind = Unknown
			if before.active() && after.active() {
				kind = ActiveUnknown
			}
			departed = nil
		}
		to = min(to, width.Milliseconds())
		place(result.Hours, time.Hour, width.Milliseconds(), from, to, kind)
		place(result.Minutes, time.Minute, width.Milliseconds(), from, to, kind)
		if !before.known() || !after.known() || before == Mixed || after == Mixed {
			departed = nil
		}
		if !inside || before == after || !before.known() || !after.known() || !archive && a.At.Before(result.Start) {
			continue
		}
		change := Change{From: before, To: after, Previous: a.At, At: p.At}
		if before.direct() && after.relay() {
			departed = p
		}
		if before.relay() && after.direct() && departed != nil {
			ms := time.Duration(p.OffsetNS - departed.OffsetNS).Milliseconds()
			if ms > 0 && ms <= width.Milliseconds() {
				change.ReturnAfterMS = &ms
			}
			departed = nil
		}
		result.Changes = append(result.Changes, change)
	}
	for _, bucket := range result.Hours {
		for k, ms := range bucket {
			result.Totals[k] += ms
		}
	}
	result.ChangeCount = len(result.Changes)
	if len(result.Changes) > maxChanges {
		result.Changes = result.Changes[len(result.Changes)-maxChanges:]
	}
	return result, nil
}
