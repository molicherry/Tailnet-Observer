package history

import (
	"context"
	"math"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// CounterFrame is local storage data. No counter source, generation, raw
// sequence, network address or session identifier leaves the query.
type CounterFrame struct {
	Passive             *protocol.PassiveInterval
	Generation, Changes uint64
	Paths               [4]protocol.PathCounters
}

type CoreChange struct {
	At            time.Time          `json:"at"`
	Previous      protocol.PathType  `json:"previous"`
	Current       protocol.PathType  `json:"current"`
	PreviousRelay string             `json:"previous_relay,omitempty"`
	CurrentRelay  string             `json:"current_relay,omitempty"`
	Event         protocol.EventType `json:"event"`
}

// Decimal strings preserve the full uint64 range in browsers.
type PathTotal struct {
	Path      protocol.PathType `json:"path"`
	TxBytes   uint64            `json:"tx_bytes,string"`
	RxBytes   uint64            `json:"rx_bytes,string"`
	TxPackets uint64            `json:"tx_packets,string"`
	RxPackets uint64            `json:"rx_packets,string"`
}
type TrafficReport struct {
	Passive       *PassiveStats `json:"passive,omitempty"`
	Paths         []PathTotal   `json:"paths"`
	Intervals     int           `json:"intervals"`
	CoveredMS     int64         `json:"covered_ms"`
	Breaks        int           `json:"breaks"`
	Resets        int           `json:"resets"`
	Events        []CoreChange  `json:"events"`
	EventsLimited bool          `json:"events_limited"`
	EventGaps     int           `json:"event_gaps"`
}

// CoreTraffic recomputes complete intervals in event-time order. A query is
// scoped to one approved writer. Lite has no per-path counters and no other
// writer's intervals can be included. Never prorate a boundary or infer the
// traffic on one direction from the other. A discontinuity in any counter
// invalidates that pair, not the baseline for the next intact interval.
func CoreTraffic(ctx context.Context, samples []Sample, events []CoreChange, start, end time.Time, limited bool) (*TrafficReport, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r := &TrafficReport{Paths: []PathTotal{}, Events: events, EventsLimited: limited}
	if r.Events == nil {
		r.Events = []CoreChange{}
	}
	if len(r.Events) > MaxChanges {
		r.Events = r.Events[len(r.Events)-MaxChanges:]
		r.EventsLimited = true
	}
	var totals [4]PathTotal
	var passive passiveSummary
	for i, p := range protocol.CorePaths() {
		totals[i].Path = p
	}
	var high time.Time
	for i, b := range samples {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if b.At.After(end) || b.At.Before(start) {
			continue
		}
		if b.EventGap || b.GapBefore {
			r.EventGaps++
		}
		if i == 0 || samples[i-1].At.Before(start) {
			continue
		}
		a := samples[i-1]
		elapsed, ok := continuous(a, b)
		if !ok || a.At.Before(high) || b.CoreSource == "" || a.Counters == nil || b.Counters == nil {
			r.Breaks++
			continue
		}
		next := totals
		for j, cur := range b.Counters.Paths {
			prev := a.Counters.Paths[j]
			d := protocol.ComputeCounterDelta(true, prev.TxBytes, prev.RxBytes, prev.TxPackets, prev.RxPackets,
				cur.TxBytes, cur.RxBytes, cur.TxPackets, cur.RxPackets)
			t := &next[j]
			if d.ResetDetected || t.TxBytes > math.MaxUint64-d.DeltaTxBytes || t.RxBytes > math.MaxUint64-d.DeltaRxBytes ||
				t.TxPackets > math.MaxUint64-d.DeltaTxPackets || t.RxPackets > math.MaxUint64-d.DeltaRxPackets {
				ok = false
				break
			}
			t.TxBytes += d.DeltaTxBytes
			t.RxBytes += d.DeltaRxBytes
			t.TxPackets += d.DeltaTxPackets
			t.RxPackets += d.DeltaRxPackets
		}
		if !ok {
			r.Resets++
			r.Breaks++
			continue
		}
		totals = next
		passive.add(b.Counters.Passive, a.OffsetNS)
		high = b.At
		r.Intervals++
		r.CoveredMS += min(elapsed, b.At.Sub(a.At)).Milliseconds()
	}
	if r.Intervals > 0 {
		r.Paths = totals[:]
		r.Passive = passive.finish()
	}
	return r, nil
}
