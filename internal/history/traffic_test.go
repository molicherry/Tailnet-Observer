package history

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestCoreTrafficIntervalBoundaries(t *testing.T) {
	start := time.Now().UTC().Add(-time.Hour)
	sample := func(i int) Sample {
		at := start.Add(time.Duration(i) * 30 * time.Second)
		f := &CounterFrame{Generation: 1}
		f.Passive = &protocol.PassiveInterval{SinceNS: int64(i) * int64(30*time.Second), Positions: 100, Missing: 1}
		f.Paths[0] = protocol.PathCounters{TxBytes: uint64(i) * 31, TxPackets: uint64(i)}
		f.Paths[3] = protocol.PathCounters{RxBytes: uint64(i) * 89, RxPackets: uint64(i) * 2}
		return Sample{At: at, Observed: at, Received: at, Sequence: int64(i + 1), OffsetNS: int64(i+1) * int64(30*time.Second), Session: "s", Boot: "b", Kind: Direct4, CoreSource: "incarnation", Counters: f}
	}
	run := func(s ...Sample) *TrafficReport {
		t.Helper()
		r, err := CoreTraffic(t.Context(), s, nil, start, start.Add(time.Hour), false)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := run(sample(0)); r.Intervals != 0 || len(r.Paths) != 0 {
		t.Fatal("invented baseline")
	}
	if r := run(sample(0), sample(1), sample(2)); r.Intervals != 2 || r.CoveredMS != 60000 || len(r.Paths) != 4 || r.Paths[0].TxBytes != 62 || r.Paths[3].RxBytes != 178 || r.Paths[3].RxPackets != 4 {
		t.Fatal("mixed direction", r)
	}
	for name, mutate := range map[string]func(*Sample){
		"session":       func(s *Sample) { s.Session = "new" },
		"boot":          func(s *Sample) { s.Boot = "new" },
		"generation":    func(s *Sample) { s.Counters.Generation++ },
		"no counter":    func(s *Sample) { s.Counters = nil },
		"source":        func(s *Sample) { s.CoreSource = "new core" },
		"gap":           func(s *Sample) { s.GapBefore = true },
		"untrusted":     func(s *Sample) { s.Received = s.At.Add(-MaxLead - time.Second) },
		"missing event": func(s *Sample) { s.EventCount = 2 },
		"reversed":      func(s *Sample) { s.OffsetNS = 0 },
		"jump":          func(s *Sample) { s.OffsetNS += int64(2 * time.Second) },
		"omitted":       func(s *Sample) { s.Omitted = true },
	} {
		t.Run(name, func(t *testing.T) {
			next := sample(2)
			mutate(&next)
			if r := run(sample(1), next); r.Breaks != 1 || len(r.Paths) != 0 || r.CoveredMS != 0 || r.Passive != nil {
				t.Fatal("attributed broken pair", r)
			}
		})
	}
	next := sample(2)
	next.Counters.Passive.SinceNS++
	if r := run(sample(1), next); r.Intervals != 1 || r.Passive != nil {
		t.Fatal("unrelated quality baseline accepted")
	}
	next = sample(2)
	next.Counters.Paths[3].RxPackets = 0
	if r := run(sample(1), next, sample(3)); r.Resets != 1 || r.Breaks != 1 || r.Intervals != 1 || r.Paths[0].TxBytes != 31 ||
		r.Passive == nil || r.Passive.Positions != 100 {
		t.Fatal("partial delta or bad recovery", r)
	}
	next = sample(2)
	next.Counters = sample(1).Counters
	next.EventCount, next.Sequence, next.EventGap = 3, 5, true
	if r := run(sample(1), next); r.Intervals != 1 || r.EventGaps != 1 || r.Paths[0].TxBytes != 0 || r.Paths[3].RxBytes != 0 {
		t.Fatal("measured zero lost", r)
	}
	next = sample(1)
	next.Counters.Paths[1].TxBytes = math.MaxUint64
	data, err := json.Marshal(run(sample(0), next))
	if err != nil || !strings.Contains(string(data), `"18446744073709551615"`) {
		t.Fatal("wire precision")
	}
	if r := run(sample(-1), sample(0), sample(1)); r.Intervals != 1 || r.Breaks != 0 {
		t.Fatal("prorated start boundary")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := CoreTraffic(ctx, []Sample{next}, nil, start, next.At, false); err != context.Canceled {
		t.Fatal(err)
	}
}
