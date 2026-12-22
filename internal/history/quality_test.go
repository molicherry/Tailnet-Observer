package history

import (
	"math"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestQualityIncludesOnlySentAndGroupsByPath(t *testing.T) {
	if SummarizeProbes(nil, false) != nil {
		t.Fatal("fabricated data")
	}
	at := time.Unix(1000, 0).UTC()
	var rows []ingest.ProbeFields
	add := func(outcome string, path protocol.PathType, v float64) {
		p := ingest.ProbeFields{At: at.Add(time.Duration(len(rows)) * time.Second), Outcome: outcome, Method: "disco", Path: path}
		if v > 0 {
			p.RTTMs = &v
		}
		rows = append(rows, p)
	}
	add(ingest.ProbeCanceled, protocol.PathTypeUnknown, 0)
	add(ingest.ProbeUnavailable, protocol.PathTypeUnknown, 0)
	if r := SummarizeProbes(rows, false); r.LossPercent != nil || r.Sent != 0 || r.Excluded != 2 {
		t.Fatal("excluded probes must not be counted")
	}
	add(ingest.ProbeTimeout, protocol.PathTypeUnknown, 0)
	for i := 20; i > 0; i-- {
		add(ingest.ProbeReceived, protocol.PathTypeDirectIPv4, float64(i))
	}
	add(ingest.ProbeReceived, protocol.PathTypeDERP, 500)
	r := SummarizeProbes(rows, true)
	if !r.Limited || r.Sent != 22 || r.LossPercent == nil || math.Abs(*r.LossPercent-100.0/22) > 1e-9 || r.Received != 21 || r.Excluded != 2 || r.TimedOut != 1 || len(r.Paths) != 2 ||
		r.Paths[0].P50 != 10 || r.Paths[0].P95 != 19 || r.Paths[0].P99 != 20 || r.Paths[1].P50 != 500 || r.First != at || r.Last != rows[len(rows)-1].At {
		t.Fatalf("unexpected summary %+v", r)
	}
	rows[3].Method = "icmp"
	if SummarizeProbes(rows, false) != nil {
		t.Fatal("mixed protocols")
	}
}

func TestProbeJitterTracksObservationOrderByPeerAndPath(t *testing.T) {
	reply := func(at int64, ms float64, path protocol.PathType) ingest.ProbeFields {
		return ingest.ProbeFields{Peer: "alpha", At: time.Unix(at, 0), Method: "disco", Outcome: ingest.ProbeReceived, RTTMs: &ms, Path: path}
	}
	rows := []ingest.ProbeFields{
		reply(6, 14, protocol.PathTypeDirectIPv4),
		reply(1, 10, protocol.PathTypeDirectIPv4),
		reply(2, 220, protocol.PathTypeDERP),
		{Peer: "alpha", At: time.Unix(3, 0), Method: "disco", Outcome: ingest.ProbeTimeout, Path: protocol.PathTypeUnknown},
		reply(4, 18, protocol.PathTypeDirectIPv4),
		reply(5, 14, protocol.PathTypeDirectIPv6),
		reply(7, 220, protocol.PathTypeDERP),
	}
	r := SummarizeProbes(rows, false)
	if r == nil || len(r.Paths) != 3 || rows[0].At.Unix() != 6 {
		t.Fatalf("missing paths or changed input %+v", r)
	}
	for _, p := range r.Paths {
		switch p.Path {
		case protocol.PathTypeDirectIPv4:
			if p.Jitter == nil || *p.Jitter != 6 || p.P50 != 14 {
				t.Fatal("RTTs were mixed or ranked before measuring variation")
			}
		case protocol.PathTypeDirectIPv6:
			if p.Jitter != nil {
				t.Fatal("one reply cannot measure jitter")
			}
		case protocol.PathTypeDERP:
			if p.Jitter == nil || *p.Jitter != 0 {
				t.Fatal("measured zero jitter must be preserved")
			}
		}
	}
	rows[0].Peer = "beta"
	if SummarizeProbes(rows, false) != nil {
		t.Fatal("mixed peers")
	}
}

func TestLatestTrafficRefusesDiscontinuities(t *testing.T) {
	a := Sample{At: time.Unix(1000, 0), Received: time.Unix(1001, 0), Sequence: 1, CoreSource: "writer", Boot: "boot", Session: "s", Kind: Idle, Counters: &CounterFrame{Generation: 2}}
	b := a
	b.Sequence = 2
	b.OffsetNS = int64(30 * time.Second)
	b.At = b.At.Add(30 * time.Second)
	b.Received = b.At
	b.Counters = &CounterFrame{Generation: 2}
	delta := func() *IntervalTraffic {
		r, e := LatestTraffic(t.Context(), a, b)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	if r := delta(); r == nil || r.TxBytes != 0 || r.CoveredMS != 30000 {
		t.Fatal("measured zero disappeared")
	}
	b.Counters.Paths[0].TxBytes = math.MaxUint64
	b.Counters.Paths[1].TxBytes = 1
	if delta() != nil {
		t.Fatal("overflow")
	}
	b.Counters.Paths[1].TxBytes = 0
	a.Counters.Paths[0].RxBytes = 1
	if delta() != nil {
		t.Fatal("reset")
	}
	a.Counters.Paths[0].RxBytes = 0
	b.Counters.Generation = 3
	if delta() != nil {
		t.Fatal("new peer generation")
	}
	b.Counters.Generation = 2
	b.Sequence++
	if delta() != nil {
		t.Fatal("gap")
	}
}
