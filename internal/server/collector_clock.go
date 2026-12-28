package server

import (
	"math"
	"sync"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// One slot per active private source. This state is never persisted, shared
// with the public fallback or used to correct the timestamp of an event.
type collectorClocks struct {
	mu    sync.Mutex
	slots map[string]clockSlot
}

type clockSlot struct {
	key                 protocol.IdempotencyKey
	boot, snapshot      string
	captured            time.Time
	t1, t2, t3          time.Time
	measured            time.Time
	offsetMS, halfRTTMS float64
}

type receiptEstimate struct {
	EvaluatedAt   time.Time `json:"evaluated_at"`
	MeasuredAt    time.Time `json:"measured_at"`
	Until         time.Time `json:"until"`
	OffsetMS      float64   `json:"clock_offset_ms"`
	UncertaintyMS float64   `json:"clock_uncertainty_ms"`
}

// Only call after the durable snapshot won. An eventless duplicate may
// receive a new ACK without being entitled to refresh this clock state.
func (p *collectorClocks) remember(b *protocol.TelemetryBatch, ack protocol.BatchAck, values []string) {
	if p == nil || b == nil || b.Node.LatestDiagnostic == nil || ack.ClockExchange == nil || b.ClockExchange == nil ||
		ack.IdempotencyKey != b.IdempotencyKey || ack.BatchID != b.BatchID || ack.QuarantinedCount != 0 || ack.ConflictCount != 0 {
		return
	}
	d, k, x := b.Node.LatestDiagnostic, b.IdempotencyKey, ack.ClockExchange
	if k.AgentID == "" || k.InstanceID == "" || k.SessionID == "" || k.Sequence == 0 || b.BootID == "" || d.SnapshotID == "" ||
		!b.SentAt.Equal(x.T1) || !x.T1.Equal(b.ClockExchange.T1) || x.T1.IsZero() ||
		x.T2.IsZero() || x.T3.Before(x.T2) || !x.T4.IsZero() || x.T3.Sub(x.T2) >= protocol.ClockReceiptLifetime {
		return
	}
	next := clockSlot{key: k, boot: b.BootID, snapshot: d.SnapshotID, captured: d.CapturedAt, t1: x.T1, t2: x.T2, t3: x.T3}
	receipt := protocol.ReportedClockReceipt(values)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.slots == nil {
		p.slots = make(map[string]clockSlot)
	}
	if old, ok := p.slots[k.AgentID]; ok {
		// Two handlers may complete their post-commit work out of order.
		if old.key.InstanceID == k.InstanceID && (next.captured.Before(old.captured) ||
			(old.key.SessionID == k.SessionID && k.Sequence <= old.key.Sequence)) {
			return
		}
		if receipt != nil {
			next.complete(old, *receipt)
		}
	} else if len(p.slots) >= storage.MaxAdditionalCollectors+1 {
		for id, s := range p.slots {
			if next.t2.Sub(s.t3) >= protocol.ClockReceiptLifetime || s.t3.Sub(next.t2) > protocol.ClockReceiptLifetime {
				delete(p.slots, id)
			}
		}
		if len(p.slots) >= storage.MaxAdditionalCollectors+1 {
			return
		}
	}
	p.slots[k.AgentID] = next
}

func (next *clockSlot) complete(old clockSlot, receipt protocol.ClockReceipt) {
	if old.key.InstanceID != next.key.InstanceID || old.key.SessionID != next.key.SessionID || old.boot != next.boot ||
		old.key.Sequence != receipt.Sequence || !receipt.T1.Equal(old.t1) || next.t1.Before(receipt.T4) ||
		next.t2.Before(old.t3) || next.t1.Sub(old.t1) >= protocol.ClockReceiptLifetime ||
		next.t3.Sub(old.t3) >= protocol.ClockReceiptLifetime {
		return
	}
	cfg := protocol.DefaultClockConfig()
	m := protocol.ComputeExchange(protocol.ExchangeSample{T1: old.t1, T2: old.t2, T3: old.t3, T4: receipt.T4}, cfg.MaxValidRTT)
	if !m.Valid {
		return
	}
	// Server elapsed time should include the time between the client's
	// receipt and its next send. A large discontinuity is inconclusive.
	delta := next.t2.Sub(old.t3) - next.t1.Sub(receipt.T4)
	if delta < -cfg.StepResetThreshold || delta > cfg.StepResetThreshold+time.Duration(m.RTTMs*float64(time.Millisecond)) {
		return
	}
	next.measured, next.offsetMS, next.halfRTTMS = old.t3, m.ClockOffsetMs, m.RTTMs/2
}

func (p *collectorClocks) read(n storage.Node, now time.Time) (*receiptEstimate, bool) {
	if p == nil || n.Snapshot == nil || n.Snapshot.LatestDiagnostic == nil || n.ReceivedAt == nil {
		return nil, false
	}
	p.mu.Lock()
	s, ok := p.slots[n.AgentID]
	p.mu.Unlock()
	d := n.Snapshot.LatestDiagnostic
	if !ok || s.measured.IsZero() || s.key.InstanceID != n.InstanceID || s.key.SessionID != n.SessionID ||
		s.snapshot != d.SnapshotID || s.boot != d.BootID || !s.captured.Equal(d.CapturedAt) || !s.t2.Equal(*n.ReceivedAt) {
		return nil, false
	}
	cfg := protocol.DefaultClockConfig()
	until := s.measured.Add(protocol.ClockReceiptLifetime)
	// The 1 ms allowance covers local wall versus monotonic measurement
	// tolerance. Drift increases the uncertainty even on a zero-RTT sample.
	age := max(time.Duration(0), min(protocol.ClockReceiptLifetime, now.Sub(s.measured)))
	uncertainty := s.halfRTTMS + 1 + float64(age)/float64(time.Millisecond)*cfg.DriftPPM/1e6
	warn := math.Abs(s.offsetMS) > float64(cfg.OffsetWarningThreshold.Milliseconds()) || uncertainty > float64(cfg.UncertaintyWarningThreshold.Milliseconds())
	if now.Before(s.t3) || !now.Before(until) {
		// Expiry removes the numeric estimate. Do not upgrade the confidence
		// of this snapshot simply because a previous warning aged out.
		return nil, warn
	}
	return &receiptEstimate{
		MeasuredAt: s.measured.UTC(), Until: until.UTC(), EvaluatedAt: now.UTC(),
		OffsetMS: s.offsetMS, UncertaintyMS: uncertainty,
	}, warn
}
