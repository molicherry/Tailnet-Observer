package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestPrivateSamplePeriodIndependentOfTarget(t *testing.T) {
	f, browser := collectorFixture(t, false)
	if err := f.accounts.SetReportSeconds(t.Context(), 30, 15); err != nil {
		t.Fatal(err)
	}
	from := machinePeer("100.64.0.4", f.agent)
	at := time.Now().UTC().Add(-3 * time.Second)
	reg, batch := collectorSample(f.cfg.Namespace, f.cfg.AgentID, "100.64.0.4", "peer", protocol.PathTypeDirectIPv4, at)
	batch.ClockExchange = &protocol.ClockExchangeWire{T1: at}
	f.request(t, browser, registerPath, mustJSON(t, reg), 204, from)
	push := func(values ...string) {
		t.Helper()
		res := f.request(t, browser, ingestPath, mustJSON(t, batch), 200, from, func(r *http.Request) {
			for _, value := range values {
				r.Header.Add("X-Observer-Sample-Seconds", value)
			}
		})
		var ack protocol.BatchAck
		if json.Unmarshal(res.Body.Bytes(), &ack) != nil || ack.ReportSeconds != 15 || ack.ClockExchange == nil {
			t.Fatal("wrong requested interval")
		}
	}
	check := func(applied, fresh int) {
		t.Helper()
		res := f.request(t, browser, webPrefix+"snapshot", nil, 200)
		var v dashboardView
		if json.Unmarshal(res.Body.Bytes(), &v) != nil || v.Collector == nil || len(v.Links) != 2 || v.Roster == nil {
			t.Fatal("private projection missing")
		}
		c := v.Collector
		if len(v.Roster.Sources) != 1 || v.Roster.Sources[0].SampleSeconds != applied {
			t.Fatal("roster did not reflect the selected snapshot's period")
		}
		end := batch.Node.LatestDiagnostic.CapturedAt.Add(time.Duration(fresh) * time.Second)
		if c.SampleSeconds != applied || c.FreshUntil == nil || !c.FreshUntil.Equal(end) || !c.ReportingUntil.Equal(c.ReceivedAt.Add(90*time.Second)) {
			t.Fatalf("interval mismatch, got %d with expiration %v, want %d with %v", c.SampleSeconds, c.FreshUntil, applied, end)
		}
		var found bool
		for _, l := range v.Links {
			if l.Target == "peer" && l.PathUntil != nil && l.PathUntil.Equal(end) {
				found = true
			}
		}
		if !found {
			t.Fatal("path not bounded by sample interval")
		}
	}
	push("10")
	check(10, 20)
	push("30")
	check(10, 20)
	batch.BatchID = "next"
	batch.IdempotencyKey.Sequence++
	at = at.Add(time.Second)
	batch.Node.LatestDiagnostic.CapturedAt = at
	batch.Node.LatestDiagnostic.MonotonicOffsetNS = int64(time.Second)
	batch.Node.LatestDiagnostic.SnapshotID = "next"
	batch.Node.Peers[1].LastSeenAt = at
	batch.SentAt = at
	push() // Legacy collector, no confirmation. Target still 15.
	check(0, 60)
	push("10")
	check(0, 60) // a duplicate eventless batch has no new persisted receipt
}

func TestSamplePeriodsBoundedAndConcurrent(t *testing.T) {
	now := time.Now().UTC()
	p := &samplePeriods{}
	d := &protocol.DiagnosticSnapshot{CapturedAt: now, SnapshotID: "first"}
	h := func(values ...string) http.Header { return http.Header{"X-Observer-Sample-Seconds": values} }
	for _, header := range []http.Header{h("15", "10"), h("010"), h("60"), h("10,15"), h(" 15"), nil} {
		p.remember("a", "one", d, header, now)
	}
	if p.applied("a", "one", d, now) != 0 {
		t.Fatal("invalid confirmation")
	}
	var wg sync.WaitGroup
	for i := range 100 {
		wg.Go(func() {
			name := fmt.Sprintf("worker-%d", i)
			p.remember(name, "one", d, h("15"), now)
			if applied := p.applied(name, "one", d, now); applied != 0 && applied != 15 {
				t.Error("wrong period")
			}
		})
	}
	wg.Wait()
	if len(p.byWriter) != storage.MaxAdditionalCollectors+1 {
		t.Fatal("unbounded confirmation records")
	}
	d.CapturedAt = now.Add(time.Minute)
	p.remember("current", "one", d, h("10"), d.CapturedAt)
	if len(p.byWriter) != 1 || p.applied("current", "one", d, d.CapturedAt) != 10 ||
		p.applied("current", "two", d, d.CapturedAt) != 0 || p.applied("current", "one", d, now) != 0 {
		t.Fatal("old, unbound or replayed period")
	}
	if sampleEnd(d.CapturedAt, now, 15) != now.Add(30*time.Second) || sampleEnd(now, now, 90) != now.Add(time.Minute) {
		t.Fatal("future evidence extended by a sample hint")
	}
}
