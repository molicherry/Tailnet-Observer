package lite

import (
	"cmp"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// On the next sample, merge completed measurements with the core journal.
// Never evict an actual selection change in order to include a probe.
func (d *diagnostics) attach(b *protocol.TelemetryBatch, captured time.Time) {
	n, k := &b.Node, &b.IdempotencyKey
	n.ProbeMode = protocol.ProbeModeAdaptive
	n.Capabilities.CanRunActiveRTTProbe = true
	diag := n.LatestDiagnostic
	diag.Capabilities = n.Capabilities
	old := b.Events
	events := slices.Clone(old)
	missed := false
	count := len(d.results)
	pending := make([]probeReading, 0, count)
	for range count {
		r := <-d.results
		age := captured.Sub(r.at)
		wallAge := diag.CapturedAt.Sub(r.at.UTC())
		if len(events) >= ingest.MaxCoreChanges || age < 0 || age >= ingest.MaxCoreEventAge || age.Nanoseconds() > diag.MonotonicOffsetNS ||
			wallAge < 0 || wallAge >= ingest.MaxCoreEventAge || (wallAge-age).Abs() > time.Second ||
			r.source != n.Core.SourceID || r.generation != n.Core.Peers[r.id].Generation || r.generation == 0 {
			missed = true
			continue
		}
		offset := diag.MonotonicOffsetNS - age.Nanoseconds()
		method := "disco"
		if d.config.FullEcho {
			method = "icmp"
		}
		e := protocol.Event{SchemaVersion: b.SchemaVersion, AgentID: k.AgentID, InstanceID: k.InstanceID, SessionID: k.SessionID,
			TailnetID: n.Binding.TailnetID, SourceNodeID: n.Binding.NodeID, TargetNodeID: r.id,
			CounterSourceID: r.source, ObservedAt: r.at.UTC(), MonotonicOffsetNS: offset, Event: protocol.EventProbeCompleted,
			Severity: protocol.SeverityInfo, Source: protocol.SourceProbed, Confidence: protocol.ConfidenceHigh, ReasonCode: r.reason,
			Attributes: map[string]string{"method": method, "attempt": strconv.Itoa(r.attempt), "hourly_session": strconv.Itoa(r.used),
				"path": string(r.path), "outcome": r.outcome}}
		if r.outcome == ingest.ProbeReceived {
			ms := float64(r.rtt) / float64(time.Millisecond)
			e.RTTMs = &ms
		}
		if _, ok := ingest.ProbeResult(e); !ok {
			missed = true
			continue
		}
		pending = append(pending, r)
		events = append(events, e)
	}
	if len(events) > len(old) {
		// The wall clock may have coarser resolution than the monotonic
		// clock. Break exact UTC ties only, never mask a clock reversal.
		slices.SortStableFunc(events, func(a, b protocol.Event) int {
			if order := a.ObservedAt.Compare(b.ObservedAt); order != 0 {
				return order
			}
			return cmp.Compare(a.MonotonicOffsetNS, b.MonotonicOffsetNS)
		})
		prior := k.Sequence
		start := prior - uint64(max(len(old)-1, 0))
		for i := range events {
			events[i].Sequence = start + uint64(i)
		}
		k.Sequence = events[len(events)-1].Sequence
		b.Events = events
		if k.Sequence > math.MaxInt64 || !ingest.ValidBatchForChannel(b, diag.TransportMode) {
			k.Sequence, b.Events = prior, old
			pending = nil
			missed = true
		}
	}
	// A rejected merge must not contribute to future adaptive decisions.
	for _, r := range pending {
		if record, ok := d.tracks[r.id]; ok && record.source == r.source && record.generation == r.generation {
			if record.delay == nil {
				record.delay = &delayHistory{}
			}
			record.delay.add(r)
			d.tracks[r.id] = record
			d.previewEcho(r)
		}
	}
	if missed {
		d.notify("Lite diagnostic sample omitted. No matching recent observation")
	}
}

// Only after the entire merge and the current track have been verified.
// The optional UI may fall behind without interfering with the outbox.
func (d *diagnostics) previewEcho(r probeReading) {
	c := &d.config
	if c.EchoSamples == nil || !c.FullEcho || (!c.PairedEcho && len(c.Focus) != 1) || (c.PairedEcho && len(c.Focus) != 2) {
		return
	}
	index := slices.Index(c.Focus, r.id)
	if index < 0 {
		return
	}
	s := EchoSample{At: r.at.UTC(), Outcome: r.outcome, Second: index == 1}
	if r.outcome == ingest.ProbeReceived {
		s.RTT = r.rtt
	}
	select {
	case c.EchoSamples <- s:
	default:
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
