package server

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestUsageGroupsRespectPurposeAndIntervals(t *testing.T) {
	now := time.Now().UTC()
	item := func(kind string, bytes uint64, ms int64) topologyLink {
		return topologyLink{Purpose: kind, Quality: &history.Quality{Traffic: &history.IntervalTraffic{
			Start: now.Add(-time.Duration(ms) * time.Millisecond), End: now, CoveredMS: ms, TxBytes: bytes, RxBytes: bytes, TxPackets: 1, RxPackets: 2,
		}}}
	}
	links := []topologyLink{item("business", 20, 10000), item("business", 7, 10000), {Purpose: "business"}, item("mixed", 21, 10000), {Purpose: "monitoring"}}
	u := groupTraffic(links)
	if len(u) != 3 || u[0].Purpose != "business" || u[0].Measured != 2 || u[0].Directions != 3 || u[0].Traffic.TxBytes != 27 ||
		u[0].Traffic.RxPackets != 4 || u[1].Purpose != "monitoring" || u[1].Traffic != nil || u[2].Traffic.RxBytes != 21 ||
		links[0].Quality.Traffic.TxBytes != 20 {
		t.Fatal("combined different purposes, altered sources or counted missing counters")
	}
	for _, extra := range []topologyLink{item("business", 2, 15000), item("business", math.MaxUint64, 10000)} {
		if groupTraffic(append(links, extra))[0].Traffic != nil {
			t.Fatal("invalid interval reported")
		}
	}
	if g := groupTraffic([]topologyLink{item("mixed", 0, 10000)}); g[0].Traffic == nil || g[0].Traffic.TxBytes != 0 {
		t.Fatal("measured idle lost")
	}
}

func TestReportVolumeCountsAcceptedCompressedBodies(t *testing.T) {
	f, b := collectorFixture(t, false)
	reg, batch := collectorSample(f.cfg.Namespace, f.cfg.AgentID, "100.64.0.4", "observer", protocol.PathTypeDirectIPv4, time.Now().UTC())
	from := machinePeer("100.64.0.4", f.agent)
	f.request(t, b, registerPath, mustJSON(t, reg), 204, from)
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	if _, err := z.Write(mustJSON(t, batch)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	send := func(r *http.Request) { from(r); r.Header.Set("Content-Encoding", "gzip") }
	f.request(t, b, ingestPath, []byte("bad"), 400, send)
	for range 2 {
		f.request(t, b, ingestPath, buf.Bytes(), 200, send)
	}
	r := f.request(t, b, webPrefix+"topology", nil, 200)
	var graph networkTopology
	if err := json.Unmarshal(r.Body.Bytes(), &graph); err != nil {
		t.Fatal(err)
	}
	s := graph.Sources[0]
	if s.Reports == nil || s.Reports.Bytes != uint64(2*buf.Len()) || s.Reports.Requests != 2 || !s.Reports.End.Equal(graph.ServerTime) {
		t.Fatal("report accounting included a failure or measured inflated bytes")
	}
	if len(s.Usage) != 2 || s.Usage[0].Purpose != "business" || s.Usage[1].Purpose != "monitoring" || s.Usage[1].Traffic != nil {
		t.Fatal("invented wire counters for Lite")
	}
}

func TestReportMeterConcurrentAndBounded(t *testing.T) {
	at := time.Now().UTC()
	var m reportMeter
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			for range 20 {
				m.record("writer", 11, at)
				m.volume("writer", at)
			}
		})
	}
	wg.Wait()
	if v := m.volume("writer", at); v == nil || v.Bytes != 2200 || v.Requests != 200 {
		t.Fatal("lost upload")
	}
	if m.volume("writer", at.Add(300*time.Second)) != nil || m.volume("other", at) != nil || m.volume("writer", at.Add(-time.Millisecond)) != nil {
		t.Fatal("invented or expired observation")
	}
	for i := range 200 {
		m.record(fmt.Sprint(i), 3, at.Add(time.Duration(i+1)*time.Second))
	}
	if len(m.byAgent) > storage.MaxAdditionalCollectors+1 || m.volume("writer", at) != nil {
		t.Fatal("unbounded report meter")
	}
}
