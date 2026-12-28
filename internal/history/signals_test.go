package history

import (
	"context"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func recordedSignals(at time.Time) []Sample {
	var samples []Sample
	for i := 0; i < 5; i++ {
		stamp := at.Add(time.Duration(i-4) * 20 * time.Second)
		kind := Direct4
		f := &CounterFrame{Generation: 1}
		if i > 0 {
			f.Paths[0] = protocol.PathCounters{TxBytes: 128, TxPackets: 1}
		}
		if i == 2 {
			f.Changes = 1
		}
		if i >= 2 {
			kind = DERP
			f.Paths[3] = protocol.PathCounters{RxPackets: uint64(i - 1), RxBytes: uint64(i-1) * 128}
		}
		if i == 4 {
			f.Passive = &protocol.PassiveInterval{SinceNS: int64(60 * time.Second), Positions: 75, Missing: 1}
		}
		samples = append(samples, Sample{At: stamp, Observed: stamp, Received: stamp, Sequence: int64(i + 1), OffsetNS: int64(i) * int64(20*time.Second),
			Session: "session", Boot: "boot", Kind: kind, CoreSource: "source", Counters: f})
	}
	return samples
}

func TestDirectionSignalsSustainedActiveFallback(t *testing.T) {
	end := time.Now().UTC()
	run := func(s []Sample) Signals {
		t.Helper()
		v, e := DirectionSignals(t.Context(), s, end, end.Add(time.Second))
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	s := recordedSignals(end)
	v := run(s)
	want := SustainedFallback{Direct: s[1].At, FirstRelay: s[2].At, LastRelay: end}
	if v.Fallback == nil || *v.Fallback != want || v.Inbound == nil || v.Inbound.Heartbeat || !v.Inbound.Start.Equal(s[3].At) {
		t.Fatal(v)
	}
	for label, change := range map[string]func([]Sample){
		"idle":                       func(s []Sample) { s[1].Kind = Idle },
		"prior relay":                func(s []Sample) { s[0].Kind = PeerRelay },
		"mixed":                      func(s []Sample) { s[3].Kind = Mixed },
		"stale":                      func(s []Sample) { s[2].Observed = s[2].At.Add(-time.Minute) },
		"silent direct":              func(s []Sample) { s[1].Counters.Paths[0] = s[0].Counters.Paths[0] },
		"silent relay":               func(s []Sample) { s[4].Counters.Paths[3] = s[3].Counters.Paths[3] },
		"new generation":             func(s []Sample) { s[2].Counters.Generation++ },
		"restart":                    func(s []Sample) { s[1].Boot = "previous" },
		"duplicate":                  func(s []Sample) { s[0].At = s[1].At },
		"counter decrease":           func(s []Sample) { s[2].Counters.Paths[0] = protocol.PathCounters{} },
		"invalid offset":             func(s []Sample) { s[2].OffsetNS = 0 },
		"relay after another change": func(s []Sample) { s[4].Counters.Changes = 1 },
		"unconfirmed change":         func(s []Sample) { s[2].Counters.Changes = 0 },
		"dropped events":             func(s []Sample) { s[2].EventGap = true },
		"offline backlog":            func(s []Sample) { s[0].Received = end },
		"queue gap":                  func(s []Sample) { s[1].GapBefore = true },
		"only one relay observation": func(s []Sample) { s[3].Observed = s[2].Observed },
		"old endpoint":               func(s []Sample) { s[4].At = s[4].At.Add(-time.Second) },
		"skew":                       func(s []Sample) { s[0].Received = s[0].At.Add(-MaxLead - time.Second) },
		"too brief":                  func(s []Sample) { s[4].Observed = s[2].At.Add(25 * time.Second) },
	} {
		s := recordedSignals(end)
		change(s)
		if got := run(s); got.Fallback != nil {
			t.Errorf("accepted %s", label)
		}
	}
	if v := run(s[1:]); v.Fallback != nil {
		t.Fatal("direct baseline omitted")
	}
	if got, e := DirectionSignals(t.Context(), s, end, end.Add(Lifetime)); e != nil || got != (Signals{}) {
		t.Fatal("old samples")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := DirectionSignals(ctx, s, end, end); e == nil {
		t.Fatal("cancellation ignored")
	}
}

func TestIncomingMustBeAuthenticatedAndContinuous(t *testing.T) {
	end := time.Now().UTC()
	for i, fn := range []func(*Sample){
		func(s *Sample) { s.Counters.Passive = nil },
		func(s *Sample) { s.Counters.Passive.SinceNS++ },
		func(s *Sample) { s.Counters.Passive.Missing = s.Counters.Passive.Positions },
		func(s *Sample) { s.Counters.Paths[3].RxPackets = 2 },
		func(s *Sample) { s.Counters.Paths[3].RxBytes = 256 },
		func(s *Sample) { s.Counters.Passive.Limited = true },
		func(s *Sample) { s.EventGap = true },
		func(s *Sample) { s.CoreSource = "other" },
		func(s *Sample) { s.Kind = Idle },
	} {
		v := recordedSignals(end)
		fn(&v[4])
		got, e := DirectionSignals(t.Context(), v, end, end)
		if e != nil || got.Inbound != nil {
			t.Errorf("case %d", i)
		}
	}
}
