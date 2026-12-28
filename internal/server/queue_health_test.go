package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestQueueHealthFollowsPrivateSnapshotOnly(t *testing.T) {
	f, b := collectorFixture(t, false)
	ctx := t.Context()
	ns := f.cfg.Namespace
	primary := machinePeer("100.64.0.4", f.agent)
	reader := machinePeer("100.64.0.3", f.reader)
	start := time.Now().UTC().Add(-4 * time.Minute)
	makeBatch := func(i int, at time.Time) (protocol.Registration, protocol.TelemetryBatch) {
		reg, batch := collectorSample(ns, f.cfg.AgentID, "100.64.0.4", "second", protocol.PathTypeDirectIPv4, at)
		batch.BatchID = "delivery-" + strconv.Itoa(i)
		batch.Node.LatestDiagnostic.SnapshotID = batch.BatchID
		batch.Node.LatestDiagnostic.MonotonicOffsetNS = int64(i) * int64(time.Second)
		batch.IdempotencyKey.Sequence = uint64(i)
		return reg, batch
	}
	reg, first := makeBatch(1, start)
	first.Node.LatestDiagnostic.OfflineCacheStatus = protocol.OfflineCacheBuffering
	f.request(t, b, registerPath, mustJSON(t, reg), 204, primary)
	load := func() *collectorDelivery {
		t.Helper()
		w := f.request(t, b, webPrefix+"snapshot", nil, 200)
		var v dashboardView
		if json.Unmarshal(w.Body.Bytes(), &v) != nil || v.Roster == nil || len(v.Roster.Sources) != 1 || strings.Contains(w.Body.String(), "observer_queue_v1") || strings.Contains(w.Body.String(), "invalid-synthetic") {
			t.Fatal("unexpected roster or raw queue value")
		}
		return v.Roster.Sources[0].Delivery
	}
	if load() != nil {
		t.Fatal("invented health on registration")
	}
	push := func(batch protocol.TelemetryBatch, version string, headers ...string) protocol.BatchAck {
		t.Helper()
		w := f.request(t, b, ingestPath, mustJSON(t, batch), 200, primary, func(r *http.Request) {
			if version != "" {
				r.Header.Set(protocol.ClientVersionHeader, version)
			}
			for _, value := range headers {
				r.Header.Add(protocol.QueueHealthHeader, value)
			}
		})
		var ack protocol.BatchAck
		if json.Unmarshal(w.Body.Bytes(), &ack) != nil {
			t.Fatal("missing receipt")
		}
		return ack
	}
	// The collector cannot self-assert trusted clock quality (ADR-0010).
	first.Node.LatestDiagnostic.TimeQualityWarning = true
	f.request(t, b, ingestPath, mustJSON(t, first), 400, primary)
	if load() != nil {
		t.Fatal("invalid time assertion produced evidence")
	}
	first.Node.LatestDiagnostic.TimeQualityWarning = false
	health := protocol.QueueHealth{Pending: 3, Discarded: 4, SampleFailures: 7}
	push(first, "25d", health.HeaderValue())
	d := load()
	if d == nil || d.Queue == nil || *d.Queue != health || d.ReceivedAt.IsZero() || d.ClockWarning || d.EventGap || d.Cache != protocol.OfflineCacheBuffering {
		t.Fatal("health values do not describe the accepted batch", d)
	}
	if w := f.request(t, b, webPrefix+"snapshot", nil, 200); !strings.Contains(w.Body.String(), `"sample_failures":7`) || strings.Contains(w.Body.String(), health.HeaderValue()) {
		t.Fatal("unexpected admin projection")
	}
	checkPrivate := func(raw string) {
		t.Helper()
		for _, forbidden := range []string{`"delivery"`, `"queue"`, `"sample_failures"`, "observer_queue_v1", health.HeaderValue()} {
			if strings.Contains(raw, forbidden) {
				t.Fatal("private counters escaped to another projection")
			}
		}
	}
	for _, path := range []string{rosterPath, nodesPath, rosterPath + "/" + f.cfg.AgentID + "/links"} {
		checkPrivate(f.request(t, b, path, nil, 200, reader).Body.String())
	}
	checkPrivate(f.request(t, b, webPrefix+"topology", nil, 200).Body.String())
	for _, fallback := range []bool{false, true} {
		cfg := f.cfg
		cfg.liteOnly = fallback
		v, err := sourceSnapshotWithRelays(ctx, f.db, cfg, "", time.Now, false, !fallback)
		if err != nil || v.Roster == nil || len(v.Roster.Sources) != 1 {
			t.Fatal("missing reader roster", err)
		}
		checkPrivate(string(mustJSON(t, v)))
	}
	old, err := sourceSnapshot(ctx, f.db, f.cfg, "", func() time.Time { return d.ReceivedAt.Add(5 * time.Minute) }, true)
	if err != nil || old.Roster == nil || old.Roster.Sources[0].Delivery == nil || !old.Roster.Sources[0].Delivery.ReceivedAt.Equal(d.ReceivedAt) || !old.Roster.Sources[0].ReportingUntil.Before(old.ServerTime) {
		t.Fatal("old sample or its receipt became fresh")
	}
	push(first, "25d", "1/9/9/9")
	if dup := load(); dup == nil || !dup.ReceivedAt.Equal(d.ReceivedAt) || dup.Queue == nil || *dup.Queue != health {
		t.Fatal("retry replaced committed queue measurements")
	}
	_, future := makeBatch(2, time.Now().UTC().Add(36*time.Hour))
	f.request(t, b, ingestPath, mustJSON(t, future), 400, primary, func(r *http.Request) {
		r.Header.Set(protocol.ClientVersionHeader, "25d")
		r.Header.Set(protocol.QueueHealthHeader, "1/2/2/2")
	})
	if q := load(); q == nil || q.Queue == nil || *q.Queue != health {
		t.Fatal("future batch replaced current queue measurements")
	}
	for i, tc := range []struct {
		version string
		headers []string
		zero    bool
	}{
		{"25d", []string{"1/0/0/0"}, true},
		{"25d", nil, false},
		{"25d", []string{"1/0/0/0", "1/0/0/0"}, false},
		{"25d", []string{"invalid-synthetic"}, false},
		{"", []string{"1/2/3/4"}, false},
		{"invalid-synthetic", []string{"1/2/3/4"}, false},
	} {
		_, batch := makeBatch(i+3, start.Add(time.Duration(i+1)*time.Second))
		push(batch, tc.version, tc.headers...)
		updated := load()
		if updated == nil || updated.ClockWarning || updated.Cache != protocol.OfflineCacheEmpty || (updated.Queue != nil) != tc.zero || (tc.zero && *updated.Queue != (protocol.QueueHealth{})) {
			t.Fatal("missing, malformed or explicit zero health confused", i)
		}
	}
}
