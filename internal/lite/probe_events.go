package lite

import (
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// On the next sample, merge completed measurements with the core journal.
// Never evict an actual selection change in order to include a probe.
func (d *diagnostics) attach(b *protocol.TelemetryBatch) {
	n, k := &b.Node, &b.IdempotencyKey
	n.ProbeMode = protocol.ProbeModeAdaptive
	n.Capabilities.CanRunActiveRTTProbe = true
	diag := n.LatestDiagnostic
	diag.Capabilities = n.Capabilities
	old := b.Events
	events := slices.Clone(old)
	missed := false
	for range len(d.results) {
		r := <-d.results
		age := diag.CapturedAt.Sub(r.at)
		offset := diag.MonotonicOffsetNS - age.Nanoseconds()
		if len(events) >= ingest.MaxCoreChanges || age < 0 || age >= ingest.MaxCoreEventAge || offset < 0 ||
			r.source != n.Core.SourceID || r.generation != n.Core.Peers[r.id].Generation || r.generation == 0 {
			missed = true
			continue
		}
		e := protocol.Event{SchemaVersion: b.SchemaVersion, AgentID: k.AgentID, InstanceID: k.InstanceID, SessionID: k.SessionID,
			TailnetID: n.Binding.TailnetID, SourceNodeID: n.Binding.NodeID, TargetNodeID: r.id,
			CounterSourceID: r.source, ObservedAt: r.at.UTC(), MonotonicOffsetNS: offset, Event: protocol.EventProbeCompleted,
			Severity: protocol.SeverityInfo, Source: protocol.SourceProbed, Confidence: protocol.ConfidenceHigh, ReasonCode: r.reason,
			Attributes: map[string]string{"method": "disco", "attempt": strconv.Itoa(r.attempt), "hourly_session": strconv.Itoa(r.used),
				"path": string(r.path), "outcome": r.outcome}}
		if r.outcome == ingest.ProbeReceived {
			ms := float64(r.rtt) / float64(time.Millisecond)
			e.RTTMs = &ms
		}
		if _, ok := ingest.ProbeResult(e); !ok {
			missed = true
			continue
		}
		if record, ok := d.tracks[r.id]; ok && record.source == r.source && record.generation == r.generation {
			if record.delay == nil {
				record.delay = &delayHistory{}
			}
			record.delay.add(r)
			d.tracks[r.id] = record
		}
		events = append(events, e)
	}
	if len(events) > len(old) {
		slices.SortStableFunc(events, func(a, b protocol.Event) int { return a.ObservedAt.Compare(b.ObservedAt) })
		prior := k.Sequence
		start := prior - uint64(max(len(old)-1, 0))
		for i := range events {
			events[i].Sequence = start + uint64(i)
		}
		k.Sequence = events[len(events)-1].Sequence
		b.Events = events
		if k.Sequence > math.MaxInt64 || !ingest.ValidBatchForChannel(b, diag.TransportMode) {
			k.Sequence, b.Events = prior, old
			missed = true
		}
	}
	if missed {
		d.notify("Embedded diagnostic sample omitted. No matching recent observation")
	}
}

func (d *diagnostics) delivered(result deliveryResult) {
	// Authorize local scheduling only from a recent private grant and ACK.
	// A reported network or authorization failure stops new work.
	if result.private && result.err == nil {
		d.acked = d.clock.Now()
	} else {
		d.acked = time.Time{}
		d.stopProbes()
	}
}
