package server

import (
	"math"
	"sync"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// A purpose describes the endpoints, not the contents of a packet. Never
// subtract HTTP payload bytes from encrypted per-path counters.
func (cfg PrivateConfig) trafficPurpose(peer string) string {
	ns := cfg.Namespace
	if peer != ns.ServerNodeID && ns.LocalNodeID != ns.ServerNodeID {
		return "business"
	}
	if cfg.HostServer {
		return "mixed"
	}
	return "monitoring"
}

type trafficGroup struct {
	Purpose    string                   `json:"purpose"`
	Directions int                      `json:"directions"`
	Measured   int                      `json:"measured"`
	Traffic    *history.IntervalTraffic `json:"traffic,omitempty"`
}

// Group within one writer and one pair of frames. Never add directions
// from a second observer, and keep a missing interval distinct from zero.
func groupTraffic(links []topologyLink) []trafficGroup {
	var groups []trafficGroup
	for _, purpose := range []string{"business", "monitoring", "mixed"} {
		group := trafficGroup{Purpose: purpose}
		ambiguous := false
		for _, l := range links {
			if l.Purpose != purpose {
				continue
			}
			group.Directions++
			if l.Quality == nil || l.Quality.Traffic == nil {
				continue
			}
			t := l.Quality.Traffic
			group.Measured++
			sum := group.Traffic
			if sum == nil {
				c := *t
				group.Traffic = &c
				continue
			}
			if !sum.Start.Equal(t.Start) || !sum.End.Equal(t.End) || sum.CoveredMS != t.CoveredMS ||
				sum.TxBytes > math.MaxUint64-t.TxBytes || sum.RxBytes > math.MaxUint64-t.RxBytes ||
				sum.TxPackets > math.MaxUint64-t.TxPackets || sum.RxPackets > math.MaxUint64-t.RxPackets {
				ambiguous = true
				continue
			}
			sum.TxBytes += t.TxBytes
			sum.RxBytes += t.RxBytes
			sum.TxPackets += t.TxPackets
			sum.RxPackets += t.RxPackets
		}
		if ambiguous {
			group.Traffic = nil
		}
		if group.Directions > 0 {
			groups = append(groups, group)
		}
	}
	return groups
}

// Private HTTP body sizes only. A bounded, process-local five-minute meter
// counts accepted transmissions (including successful retries) as received,
// before decompression. No headers, credentials, request bodies or peer IPs.
type reportMeter struct {
	mu      sync.Mutex
	byAgent map[string]*reportSeries
}

type reportSeries struct {
	first, last time.Time
	bins        [300]reportBin
}

type reportBin struct {
	second          int64
	bytes, requests uint64
}

type reportVolume struct {
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	Last     time.Time `json:"last"`
	Bytes    uint64    `json:"bytes,string"`
	Requests uint64    `json:"requests"`
}

func (m *reportMeter) record(agent string, size int, at time.Time) {
	if m == nil || size <= 0 || size > protocol.MaxCompressedBatchBytes || at.Unix() <= 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.byAgent == nil {
		m.byAgent = make(map[string]*reportSeries)
	}
	s := m.byAgent[agent]
	if s == nil {
		if len(m.byAgent) >= storage.MaxAdditionalCollectors+1 {
			var oldest string
			for id, v := range m.byAgent {
				if oldest == "" || v.last.Before(m.byAgent[oldest].last) {
					oldest = id
				}
			}
			delete(m.byAgent, oldest)
		}
		s = &reportSeries{first: at}
		m.byAgent[agent] = s
	}
	if at.Before(s.last.Add(-time.Second)) {
		*s = reportSeries{first: at}
	}
	if s.last.Before(at) {
		s.last = at
	}
	if at.Before(s.first) {
		s.first = at
	}
	t := at.Unix()
	b := &s.bins[t%int64(len(s.bins))]
	if b.second != t {
		*b = reportBin{second: t}
	}
	b.bytes += uint64(size)
	b.requests++
}

func (m *reportMeter) volume(agent string, now time.Time) *reportVolume {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.byAgent[agent]
	if s == nil || s.last.After(now) {
		return nil
	}
	start := time.Unix(now.Unix()-int64(len(s.bins))+1, 0).UTC()
	if s.last.Before(start) {
		return nil
	}
	if start.Before(s.first) {
		start = s.first
	}
	v := &reportVolume{Start: start, End: now, Last: s.last}
	for _, b := range s.bins {
		if b.second >= start.Unix() && b.second <= now.Unix() {
			v.Bytes += b.bytes
			v.Requests += b.requests
		}
	}
	if v.Requests == 0 {
		return nil
	}
	return v
}
