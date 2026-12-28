package history

import (
	"context"
	"math"
	"slices"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Quality is evidence for exactly one observed direction. Never add the reverse
// direction's counters or use a receive/transmit difference to infer loss.
type Quality struct {
	Passive        *PassiveStats    `json:"passive,omitempty"`
	Traffic        *IntervalTraffic `json:"traffic,omitempty"`
	Probes         *ProbeStats      `json:"probes,omitempty"`
	IntervalProbes *IntervalProbes  `json:"interval_probes,omitempty"`
}

// IntervalProbes counts recorded completions in (Traffic.Start, Traffic.End].
// It is not a byte estimate. No field is emitted for an unknown interval.
type IntervalProbes struct {
	Method   string    `json:"method"`
	First    time.Time `json:"first"`
	Last     time.Time `json:"last"`
	Received int       `json:"received"`
	TimedOut int       `json:"timed_out"`
}

type IntervalTraffic struct {
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
	CoveredMS int64     `json:"covered_ms"`
	TxBytes   uint64    `json:"tx_bytes,string"`
	RxBytes   uint64    `json:"rx_bytes,string"`
	TxPackets uint64    `json:"tx_packets,string"`
	RxPackets uint64    `json:"rx_packets,string"`
}

// LatestTraffic uses the same continuity, clock and counter reset rules as
// history. A zero delta here is a measured idle interval.
func LatestTraffic(ctx context.Context, a, b Sample) (*IntervalTraffic, error) {
	report, err := CoreTraffic(ctx, []Sample{a, b}, nil, a.At, b.At, false)
	if err != nil || report.Intervals != 1 || report.CoveredMS <= 0 {
		return nil, err
	}
	r := &IntervalTraffic{Start: a.At, End: b.At, CoveredMS: report.CoveredMS}
	for _, p := range report.Paths {
		if r.TxBytes > math.MaxUint64-p.TxBytes || r.RxBytes > math.MaxUint64-p.RxBytes ||
			r.TxPackets > math.MaxUint64-p.TxPackets || r.RxPackets > math.MaxUint64-p.RxPackets {
			return nil, nil
		}
		r.TxBytes += p.TxBytes
		r.RxBytes += p.RxBytes
		r.TxPackets += p.TxPackets
		r.RxPackets += p.RxPackets
	}
	return r, nil
}

type ProbeStats struct {
	Method      string        `json:"method"`
	First       time.Time     `json:"first"`
	Last        time.Time     `json:"last"`
	Sent        int           `json:"sent"`
	Received    int           `json:"received"`
	TimedOut    int           `json:"timed_out"`
	Excluded    int           `json:"excluded"`
	LossPercent *float64      `json:"loss_percent"`
	Paths       []PathLatency `json:"paths"`
	Limited     bool          `json:"limited"`
}

type PathLatency struct {
	Path   protocol.PathType `json:"path"`
	Count  int               `json:"count"`
	P50    float64           `json:"p50_ms"`
	P95    float64           `json:"p95_ms"`
	P99    float64           `json:"p99_ms"`
	Jitter *float64          `json:"jitter_ms"`
}

// SummarizeProbes accepts validated records of one protocol from one writer.
// Timeouts have no known path. Never assign them to the last successful path.
// Jitter is the mean absolute difference of consecutive valid RTTs of the
// same type in time order. Percentiles use nearest rank over those RTTs.
func SummarizeProbes(samples []ingest.ProbeFields, limited bool) *ProbeStats {
	if len(samples) == 0 {
		return nil
	}
	byTime := func(a, b ingest.ProbeFields) int { return a.At.Compare(b.At) }
	if !slices.IsSortedFunc(samples, byTime) {
		samples = slices.Clone(samples)
		slices.SortStableFunc(samples, byTime)
	}
	first := samples[0]
	r := &ProbeStats{Method: first.Method, First: first.At, Last: samples[len(samples)-1].At, Limited: limited, Paths: []PathLatency{}}
	byPath := map[protocol.PathType][]float64{}
	for _, p := range samples {
		if p.Peer != first.Peer || p.Method != r.Method || p.Method == "" {
			return nil
		}
		switch p.Outcome {
		case ingest.ProbeTimeout:
			r.TimedOut++
		case ingest.ProbeReceived:
			if p.RTTMs == nil || !(*p.RTTMs > 0 && *p.RTTMs <= 3000) {
				return nil
			}
			byPath[p.Path] = append(byPath[p.Path], *p.RTTMs)
			r.Received++
		default:
			r.Excluded++
		}
	}
	r.Sent = r.Received + r.TimedOut
	if r.Sent > 0 {
		loss := 100 * float64(r.TimedOut) / float64(r.Sent)
		r.LossPercent = &loss
	}
	paths := protocol.CorePaths()
	for _, path := range append(paths[:], protocol.PathTypeUnknown) {
		values := byPath[path]
		if len(values) == 0 {
			continue
		}
		var jitter *float64
		if len(values) >= 2 {
			var total float64
			for i := 1; i < len(values); i++ {
				total += math.Abs(values[i] - values[i-1])
			}
			mean := total / float64(len(values)-1)
			jitter = &mean
		}
		slices.Sort(values)
		rank := func(percent int) float64 { return values[(len(values)*percent-1)/100] }
		r.Paths = append(r.Paths, PathLatency{Path: path, Count: len(values), P50: rank(50), P95: rank(95), P99: rank(99), Jitter: jitter})
	}
	return r
}
