package server

import (
	"crypto/sha256"
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// A 2-hour backlog, an independent private exchange and a retry of a
// heartbeat (no event counts). Use server times only from real receipts.
func TestPrivateClockFollowsPublishedHeartbeat(t *testing.T) {
	f, browser := collectorFixture(t, false)
	from := machinePeer("100.64.0.4", f.agent)
	reader := machinePeer("100.64.0.3", f.reader)
	start := time.Now().UTC().Add(-2 * time.Hour)
	makeBatch := func(seq int) (protocol.Registration, protocol.TelemetryBatch) {
		reg, b := collectorSample(f.cfg.Namespace, f.cfg.AgentID, "100.64.0.4", "peer", protocol.PathTypeDirectIPv4, start.Add(time.Duration(seq)*time.Second))
		b.BatchID = "sample-" + strconv.Itoa(seq)
		b.IdempotencyKey.Sequence = uint64(seq)
		d := b.Node.LatestDiagnostic
		d.SnapshotID = b.BatchID
		d.MonotonicOffsetNS = int64(seq) * int64(time.Second)
		b.SentAt = time.Now().UTC()
		b.ClockExchange = &protocol.ClockExchangeWire{T1: b.SentAt}
		return reg, b
	}
	reg, first := makeBatch(1)
	f.request(t, browser, registerPath, mustJSON(t, reg), 204, from)
	push := func(b protocol.TelemetryBatch, values ...string) protocol.BatchAck {
		t.Helper()
		res := f.request(t, browser, ingestPath, mustJSON(t, b), 200, from, func(r *http.Request) {
			r.Header.Set(protocol.ClientVersionHeader, "25d")
			for _, v := range values {
				r.Header.Add(protocol.ClockReceiptHeader, v)
			}
		})
		var ack protocol.BatchAck
		if err := json.Unmarshal(res.Body.Bytes(), &ack); err != nil || ack.ClockExchange == nil {
			t.Fatal("missing exchange", err)
		}
		return ack
	}
	load := func() *collectorDelivery {
		t.Helper()
		w := f.request(t, browser, webPrefix+"snapshot", nil, 200)
		var v dashboardView
		if json.Unmarshal(w.Body.Bytes(), &v) != nil || v.Roster == nil || len(v.Roster.Sources) != 1 || v.Roster.Sources[0].Delivery == nil {
			t.Fatal("missing delivery evidence")
		}
		return v.Roster.Sources[0].Delivery
	}
	a := push(first)
	if d := load(); d.Clock != nil || d.ClockWarning || d.DeliveryDelayMS == nil || *d.DeliveryDelayMS < 7100000 {
		t.Fatal("old sample alone is not a clock estimate")
	}
	x := a.ClockExchange
	// One millisecond per direction, client clock in sync with server.
	// Preserve the real request T1 and server turnaround in the reply.
	t4 := x.T1.Add(x.T3.Sub(x.T2) + 2*time.Millisecond)
	receipt := protocol.ClockReceipt{Sequence: 1, T1: x.T1, T4: t4}
	_, second := makeBatch(2)
	second.SentAt = t4
	second.ClockExchange.T1 = t4
	ack := push(second, receipt.HeaderValue())
	d := load()
	want := float64(x.T2.Sub(x.T1))/float64(time.Millisecond) - 1
	if d.Clock == nil || d.ClockWarning || math.Abs(d.Clock.OffsetMS-want) > 0.001 ||
		d.Clock.UncertaintyMS < 2 || d.Clock.UncertaintyMS > 3 || !d.Clock.MeasuredAt.Equal(x.T3) ||
		!d.Clock.Until.Equal(x.T3.Add(protocol.ClockReceiptLifetime)) || d.DeliveryDelayMS == nil || *d.DeliveryDelayMS < 7100000 {
		t.Fatal("delivery and two-way time evidence mixed", d.Clock)
	}
	push(second, "malformed")
	if q := load(); q.Clock == nil || !q.Clock.MeasuredAt.Equal(x.T3) || !q.ReceivedAt.Equal(d.ReceivedAt) {
		t.Fatal("an eventless replay overwrote the measured snapshot")
	}
	for _, route := range []string{nodesPath, rosterPath} {
		raw := f.request(t, browser, route, nil, 200, reader).Body.String()
		if strings.Contains(raw, "uncertainty_ms") || strings.Contains(raw, "delivery_delay_ms") || strings.Contains(raw, receipt.HeaderValue()) {
			t.Fatal("reader received private time evidence")
		}
	}
	raw := f.request(t, browser, webPrefix+"topology", nil, 200).Body.String()
	if strings.Contains(raw, "uncertainty_ms") || strings.Contains(raw, "delivery_delay_ms") {
		t.Fatal("topology exposed report timing")
	}
	receipt = protocol.ClockReceipt{Sequence: 2, T1: ack.ClockExchange.T1, T4: ack.ClockExchange.T1.Add(ack.ClockExchange.T3.Sub(ack.ClockExchange.T2) + time.Millisecond)}
	_, third := makeBatch(3)
	third.SentAt = receipt.T4
	third.ClockExchange.T1 = receipt.T4
	push(third, receipt.HeaderValue(), receipt.HeaderValue())
	if d := load(); d.Clock != nil || d.ClockWarning {
		t.Fatal("repeated clock receipt retained old estimate")
	}
}

// Give the primary and the additional writer the same sequence space,
// boot and session. Each must receive only its own private estimate.
func TestPrivateClockAdditionalCollectorAndRevocation(t *testing.T) {
	f, browser := collectorFixture(t, true)
	token := collectorToken()
	id, ns := ingest.CollectorIdentity(f.cfg.Namespace, "second", sha256.Sum256([]byte(token)))
	writer := machinePeer("100.64.0.5", token)
	decision := mustJSON(t, map[string]string{"agent_id": id})
	f.request(t, browser, rosterPath+"/request", mustJSON(t, map[string]string{"value": ns.Key()}), 200, writer)
	f.request(t, browser, approvePath, decision, 204)
	start := time.Now().UTC().Add(-2 * time.Minute)
	send := func(agent, ip string, key protocol.NamespaceBinding, from func(*http.Request), skew time.Duration) {
		t.Helper()
		now := func() time.Time { return time.Now().UTC().Add(-skew) }
		var receipt protocol.ClockReceipt
		for i := 1; i <= 2; i++ {
			reg, b := collectorSample(key, agent, ip, "peer", protocol.PathTypeDirectIPv4, start.Add(time.Duration(i)*time.Second))
			if i == 1 {
				f.request(t, browser, registerPath, mustJSON(t, reg), 204, from)
			}
			b.BatchID = "round-" + strconv.Itoa(i)
			b.Node.LatestDiagnostic.SnapshotID = b.BatchID
			b.Node.LatestDiagnostic.MonotonicOffsetNS = int64(i) * int64(time.Second)
			b.IdempotencyKey.Sequence = uint64(i)
			b.SentAt = now()
			b.ClockExchange = &protocol.ClockExchangeWire{T1: b.SentAt}
			w := f.request(t, browser, ingestPath, mustJSON(t, b), 200, from, func(r *http.Request) {
				r.Header.Set(protocol.ClientVersionHeader, "25d")
				if i == 2 {
					r.Header.Set(protocol.ClockReceiptHeader, receipt.HeaderValue())
				}
			})
			receipt = protocol.ClockReceipt{Sequence: uint64(i), T1: b.SentAt, T4: now()}
			if w.Header().Get(protocol.ServerVersionHeader) == "" || receipt.HeaderValue() == "" {
				t.Fatal("missing private acknowledgement")
			}
		}
	}
	send(f.cfg.AgentID, "100.64.0.4", f.cfg.Namespace, machinePeer("100.64.0.4", f.agent), -time.Second)
	send(id, "100.64.0.5", ns, writer, 41*time.Second)
	load := func(path string) map[string]*collectorDelivery {
		t.Helper()
		var v dashboardView
		res := f.request(t, browser, path, nil, 200)
		if json.Unmarshal(res.Body.Bytes(), &v) != nil || v.Roster == nil {
			t.Fatal("missing private roster")
		}
		got := make(map[string]*collectorDelivery)
		for _, row := range v.Roster.Sources {
			got[row.AgentID] = row.Delivery
		}
		return got
	}
	for _, path := range []string{webPrefix + "snapshot", webPrefix + "collectors/" + id + "/snapshot"} {
		d := load(path)
		a, b := d[f.cfg.AgentID], d[id]
		if len(d) != 2 || a == nil || b == nil || a.Clock == nil || b.Clock == nil || a.ClockWarning || !b.ClockWarning ||
			math.Abs(a.Clock.OffsetMS+1000) > a.Clock.UncertaintyMS || math.Abs(b.Clock.OffsetMS-41000) > b.Clock.UncertaintyMS {
			t.Fatal("collector identity, uncertainty or warning mixed")
		}
	}
	f.request(t, browser, revokePath, decision, 204)
	rows := load(webPrefix + "snapshot")
	if len(rows) != 1 || rows[f.cfg.AgentID] == nil || rows[f.cfg.AgentID].Clock == nil || rows[id] != nil {
		t.Fatal("revoked source still visible or active estimate lost")
	}
}

func clockTestSnapshot(i int, at time.Time, skew time.Duration) (*protocol.TelemetryBatch, protocol.BatchAck, storage.Node) {
	key := protocol.IdempotencyKey{AgentID: "agent", InstanceID: "instance", SessionID: "session", Sequence: uint64(i)}
	t1 := at.Add(-skew)
	d := &protocol.DiagnosticSnapshot{BootID: "boot", SnapshotID: "batch-" + strconv.Itoa(i), CapturedAt: t1}
	b := &protocol.TelemetryBatch{BatchID: d.SnapshotID, BootID: d.BootID, IdempotencyKey: key, SentAt: t1, ClockExchange: &protocol.ClockExchangeWire{T1: t1}, Node: protocol.NodeSnapshot{LatestDiagnostic: d}}
	x := &protocol.ClockExchangeWire{T1: t1, T2: at.Add(5 * time.Millisecond), T3: at.Add(15 * time.Millisecond)}
	ack := protocol.BatchAck{IdempotencyKey: key, BatchID: b.BatchID, ClockExchange: x}
	n := storage.Node{AgentID: key.AgentID, InstanceID: key.InstanceID, SessionID: key.SessionID, ReceivedAt: &x.T2, Snapshot: &b.Node}
	return b, ack, n
}

func TestPrivateClockWarningsAndAge(t *testing.T) {
	at := time.Date(2026, 1, 20, 0, 0, 0, 0, time.UTC)
	for _, delta := range []time.Duration{-31 * time.Second, -500 * time.Millisecond, 0, 30 * time.Second, 31 * time.Second} {
		clock := new(collectorClocks)
		b, a, _ := clockTestSnapshot(1, at, delta)
		clock.remember(b, a, nil)
		h := protocol.ClockReceipt{Sequence: 1, T1: b.SentAt, T4: b.SentAt.Add(20 * time.Millisecond)}
		second, ack, n := clockTestSnapshot(2, at.Add(30*time.Second), delta)
		clock.remember(second, ack, []string{h.HeaderValue()})
		now := ack.ClockExchange.T3
		d, warn := clock.read(n, now)
		if d == nil || !d.EvaluatedAt.Equal(now) || d.OffsetMS != float64(delta.Milliseconds()) || math.Abs(d.UncertaintyMS-9) > 0.0001 || warn != (delta.Abs() > 30*time.Second) {
			t.Fatal("wrong offset, age or warning", delta, d, warn)
		}
		aged, _ := clock.read(n, now.Add(50*time.Second))
		if aged == nil || !aged.EvaluatedAt.Equal(now.Add(50*time.Second)) || aged.UncertaintyMS <= d.UncertaintyMS {
			t.Fatal("uncertainty failed to age")
		}
		if expired, flag := clock.read(n, d.Until); expired != nil || flag != warn {
			t.Fatal("expiry resurrected a measurement or erased its warning")
		}
		n.SessionID = "reset"
		if v, w := clock.read(n, now); v != nil || w {
			t.Fatal("cross-session estimate")
		}
	}
	clock := new(collectorClocks)
	b, a, _ := clockTestSnapshot(1, at, 0)
	h := protocol.ClockReceipt{Sequence: 1, T1: b.SentAt, T4: at.Add(11*time.Second + 10*time.Millisecond)}
	clock.remember(b, a, nil)
	second, ack, n := clockTestSnapshot(2, at.Add(30*time.Second), 0)
	clock.remember(second, ack, []string{h.HeaderValue()})
	if d, w := clock.read(n, ack.ClockExchange.T3); d == nil || !w || d.UncertaintyMS <= 5000 {
		t.Fatal("slow exchange should warn even at modest offset")
	}
}

func TestPrivateClockRejectsUnmatchedExchanges(t *testing.T) {
	at := time.Date(2026, 5, 19, 0, 0, 0, 0, time.UTC)
	for _, tc := range []string{"sequence", "timestamp", "agent", "instance", "session", "restart", "new-server", "client-jump", "server-jump", "expired", "negative-rtt", "missing", "out-of-order", "delayed-response"} {
		t.Run(tc, func(t *testing.T) {
			p := new(collectorClocks)
			b, a, _ := clockTestSnapshot(1, at, 0)
			h := protocol.ClockReceipt{Sequence: 1, T1: b.SentAt, T4: at.Add(20 * time.Millisecond)}
			second, ack, n := clockTestSnapshot(2, at.Add(20*time.Second), 0)
			switch tc {
			case "sequence":
				h.Sequence++
			case "timestamp":
				h.T1 = h.T1.Add(time.Nanosecond)
			case "agent":
				b.IdempotencyKey.AgentID = "other"
			case "instance":
				b.IdempotencyKey.InstanceID = "other"
			case "session":
				b.IdempotencyKey.SessionID = "other"
			case "restart":
				b.BootID = "other"
			case "client-jump":
				second, ack, n = clockTestSnapshot(2, at.Add(20*time.Second), -5*time.Second)
			case "server-jump":
				second, ack, n = clockTestSnapshot(2, at.Add(20*time.Second), 5*time.Second)
			case "expired":
				second, ack, n = clockTestSnapshot(2, at.Add(protocol.ClockReceiptLifetime), 0)
			case "negative-rtt":
				h.T4 = at.Add(time.Millisecond)
			case "missing":
				a.ClockExchange = nil
			case "out-of-order":
				second, ack, n = clockTestSnapshot(2, at.Add(time.Millisecond), 0)
			case "delayed-response":
				h.T4 = at.Add(24 * time.Second)
			}
			a.IdempotencyKey = b.IdempotencyKey
			p.remember(b, a, nil)
			if tc == "new-server" {
				p = new(collectorClocks)
			}
			p.remember(second, ack, []string{h.HeaderValue()})
			if value, w := p.read(n, ack.ClockExchange.T3); value != nil || w {
				t.Fatal("unverified time evidence")
			}
		})
	}
}

func TestPrivateClockBoundedConcurrentUpdates(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	p := new(collectorClocks)
	var wg sync.WaitGroup
	for i := range storage.MaxAdditionalCollectors + 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 1; j <= 3; j++ {
				b, a, n := clockTestSnapshot(j, at.Add(time.Duration(j)*time.Second), 0)
				b.IdempotencyKey.AgentID = "agent-" + strconv.Itoa(i)
				a.IdempotencyKey = b.IdempotencyKey
				n.AgentID = b.IdempotencyKey.AgentID
				p.remember(b, a, nil)
				if d, _ := p.read(n, a.ClockExchange.T3); d != nil {
					t.Error("unmeasured slot has an estimate")
				}
			}
		}()
	}
	wg.Wait()
	if len(p.slots) != storage.MaxAdditionalCollectors+1 {
		t.Fatal("unbounded receipt state")
	}
	b, a, _ := clockTestSnapshot(5, at.Add(2*time.Minute), 0)
	p.remember(b, a, nil)
	if len(p.slots) != 1 {
		t.Fatal("old slots did not expire")
	}
}
