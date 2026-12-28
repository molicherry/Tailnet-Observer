package sdk

import (
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestPrivateReceiptBoundToTargetAndBatch(t *testing.T) {
	at := time.Date(2026, 5, 1, 0, 0, 0, 5, time.UTC)
	b := protocol.TelemetryBatch{SchemaVersion: 1, BatchID: "sample", BootID: "boot", TargetNamespaceKey: "target", SentAt: at,
		IdempotencyKey: protocol.IdempotencyKey{AgentID: "agent", InstanceID: "instance", SessionID: "session", Sequence: 1}}
	ack := protocol.BatchAck{SchemaVersion: 1, BatchID: b.BatchID, IdempotencyKey: b.IdempotencyKey, ServerVersion: "25d", AckedThroughSeq: 1,
		ClockExchange: &protocol.ClockExchangeWire{T1: at, T2: at.Add(100 * time.Millisecond), T3: at.Add(110 * time.Millisecond)}}
	got := at.Add(50 * time.Millisecond)
	const endpoint = "https://example.test/api/v1/telemetry/batch"
	first := privateReceipt(endpoint, b, ack, at, got)
	if first == nil || first.header(endpoint, b, got) != "" {
		t.Fatal("receipt missing or accepted on a replay")
	}
	newer := b
	newer.IdempotencyKey.Sequence = 2
	later := at.Add(time.Second)
	m := protocol.ReportedClockReceipt([]string{first.header(endpoint, newer, later)})
	if m == nil || m.Sequence != 1 || !m.T1.Equal(at) || !m.T4.Equal(got) {
		t.Fatal("missing privately measured timestamps")
	}
	for i, change := range []func(*protocol.BatchAck){
		func(a *protocol.BatchAck) { a.ServerVersion = "" },
		func(a *protocol.BatchAck) { a.ClockExchange = nil },
		func(a *protocol.BatchAck) { a.ClockExchange.T1 = at.Add(-1) },
		func(a *protocol.BatchAck) { a.ClockExchange.T3 = at },
		func(a *protocol.BatchAck) { a.ClockExchange.T3 = at.Add(time.Second) },
		func(a *protocol.BatchAck) { a.ClockExchange.T4 = got },
		func(a *protocol.BatchAck) { a.IdempotencyKey.SessionID = "other" },
		func(a *protocol.BatchAck) { a.BatchID = "old" },
		func(a *protocol.BatchAck) { a.AckedThroughSeq++ },
		func(a *protocol.BatchAck) { a.SchemaVersion++ },
		func(a *protocol.BatchAck) { a.AcceptedCount++ },
		func(a *protocol.BatchAck) { a.DuplicateCount++ },
		func(a *protocol.BatchAck) { a.QuarantinedCount++ },
		func(a *protocol.BatchAck) { a.ConflictCount++ },
	} {
		bad := ack
		x := *ack.ClockExchange
		bad.ClockExchange = &x
		change(&bad)
		if privateReceipt(endpoint, b, bad, at, got) != nil {
			t.Fatal("accepted invalid exchange", i)
		}
	}
	if privateReceipt(endpoint, b, ack, at, at.Add(-1)) != nil || privateReceipt(endpoint, b, ack, at, at.Add(protocol.ClockReceiptLifetime)) != nil ||
		first.header(endpoint, newer, got.Add(-1)) != "" || first.header(endpoint, newer, at.Add(protocol.ClockReceiptLifetime)) != "" ||
		first.header(endpoint+"2", newer, later) != "" {
		t.Fatal("clock or endpoint boundary")
	}
	var wg sync.WaitGroup
	for _, change := range []func(*protocol.TelemetryBatch){
		func(next *protocol.TelemetryBatch) { next.TargetNamespaceKey = "different" },
		func(next *protocol.TelemetryBatch) { next.BootID = "new" },
		func(next *protocol.TelemetryBatch) { next.IdempotencyKey.InstanceID = "other" },
		func(next *protocol.TelemetryBatch) { next.IdempotencyKey.AgentID = "other" },
		func(next *protocol.TelemetryBatch) { next.IdempotencyKey.SessionID = "other" },
	} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			next := newer
			change(&next)
			if first.header(endpoint, next, later) != "" || first.header(endpoint, newer, later) == "" {
				t.Error("receipt lost target binding")
			}
		}()
	}
	wg.Wait()
}
