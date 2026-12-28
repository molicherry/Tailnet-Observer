package history

import (
	"context"
	"math/big"
	"slices"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// RelayPeriod is a view of one writer and one peer. DERP counters include
// every region. A selected relay name cannot identify the carrier of bytes.
type RelayPeriod struct {
	CoveredMS     int64         `json:"covered_ms"`
	KnownMS       int64         `json:"known_ms"`
	UnknownMS     int64         `json:"unknown_ms"`
	IdleMS        int64         `json:"idle_ms"`
	DERPMS        int64         `json:"derp_ms"`
	Breaks        int           `json:"breaks"`
	EventGaps     int           `json:"event_gaps"`
	Limited       bool          `json:"limited"`
	Volume        *RelayVolume  `json:"volume,omitempty"`
	Probes        []RelayProbes `json:"probes"`
	ProbesLimited bool          `json:"probes_limited"`
}

// Decimal strings allow totals over all four transports to exceed uint64.
type RelayVolume struct {
	Tx     string `json:"tx"`
	Rx     string `json:"rx"`
	DERPTx string `json:"derp_tx"`
	DERPRx string `json:"derp_rx"`
}

// Only completed, same-method attempts enter the reachability denominator.
// A timeout is never charged to a relay. ICMP does not identify its path.
type RelayProbes struct {
	Method   string    `json:"method"`
	Sent     int       `json:"sent"`
	Received int       `json:"received"`
	Excluded int       `json:"excluded"`
	All      *RelayRTT `json:"all,omitempty"`
	DERP     *RelayRTT `json:"derp,omitempty"`
}

type RelayRTT struct {
	Samples int     `json:"samples"`
	P50     float64 `json:"p50_ms"`
	P95     float64 `json:"p95_ms"`
}

func relayRTT(times []float64) *RelayRTT {
	if len(times) == 0 {
		return nil
	}
	slices.Sort(times)
	n := len(times)
	return &RelayRTT{Samples: n, P50: times[(n*50-1)/100], P95: times[(n*95-1)/100]}
}

func relayProbes(samples []ingest.ProbeFields, method string, start, end time.Time) *RelayProbes {
	r := &RelayProbes{Method: method}
	var all, via []float64
	for _, p := range samples {
		if p.Method != method || p.At.Before(start) || !p.At.Before(end) {
			continue
		}
		switch p.Outcome {
		case ingest.ProbeReceived:
			if p.RTTMs == nil || !(*p.RTTMs > 0 && *p.RTTMs <= 3000) {
				r.Excluded++
				continue
			}
			all = append(all, *p.RTTMs)
			if method == "disco" && p.Path == protocol.PathTypeDERP {
				via = append(via, *p.RTTMs)
			}
			r.Sent++
			r.Received++
		case ingest.ProbeTimeout:
			r.Sent++
		default:
			r.Excluded++
		}
	}
	if r.Sent+r.Excluded == 0 {
		return nil
	}
	r.All, r.DERP = relayRTT(all), relayRTT(via)
	return r
}

// RelayWindow runs on validated raw evidence only. Neither samples crossing
// the boundary nor approximate hourly rollups can prove a byte delta.
func RelayWindow(ctx context.Context, samples []Sample, probes []ingest.ProbeFields, start, end time.Time, limited, probesLimited bool) (RelayPeriod, error) {
	if err := ctx.Err(); err != nil {
		return RelayPeriod{}, err
	}
	for len(samples) > 0 && samples[0].At.Before(start) {
		samples = samples[1:]
	}
	report, err := BuildWindow(ctx, samples, start, end, limited, false)
	if err != nil {
		return RelayPeriod{}, err
	}
	traffic, err := CoreTraffic(ctx, samples, nil, start, end, limited)
	if err != nil {
		return RelayPeriod{}, err
	}
	r := RelayPeriod{
		CoveredMS: traffic.CoveredMS, KnownMS: report.Totals.KnownMS(),
		IdleMS: report.Totals[Idle], DERPMS: report.Totals[DERP],
		Breaks: traffic.Breaks, EventGaps: traffic.EventGaps, Limited: limited,
		ProbesLimited: probesLimited, Probes: []RelayProbes{},
	}
	r.UnknownMS = end.Sub(start).Milliseconds() - r.IdleMS - r.KnownMS
	if traffic.Intervals > 0 {
		var tx, rx, n big.Int
		v := &RelayVolume{}
		for _, p := range traffic.Paths {
			tx.Add(&tx, n.SetUint64(p.TxBytes))
			rx.Add(&rx, n.SetUint64(p.RxBytes))
			if p.Path == protocol.PathTypeDERP {
				v.DERPTx, v.DERPRx = n.SetUint64(p.TxBytes).String(), n.SetUint64(p.RxBytes).String()
			}
		}
		v.Tx, v.Rx = tx.String(), rx.String()
		r.Volume = v
	}
	for _, method := range []string{"icmp", "disco"} {
		if p := relayProbes(probes, method, start, end); p != nil {
			r.Probes = append(r.Probes, *p)
		}
	}
	return r, ctx.Err()
}
