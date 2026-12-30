package history

import (
	"context"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"slices"
	"testing"
	"time"
)

func measuredWindow(end time.Time, n int) []Sample {
	s := make([]Sample, n)
	for i := range s {
		at := end.Add(time.Duration(i+1-n) * 20 * time.Second)
		f := &CounterFrame{Generation: 1}
		f.Paths[0] = protocol.PathCounters{RxPackets: uint64(i * 60), RxBytes: uint64(i * 8000)}
		if i > 0 {
			f.Passive = &protocol.PassiveInterval{SinceNS: int64(i-1) * int64(20*time.Second), Path: protocol.PathTypeDirectIPv4, Positions: 60, Missing: 3, RTTUS: []uint32{21000, 22000, 23000}}
		}
		s[i] = Sample{At: at, Received: at, Observed: at, Sequence: int64(i + 1), OffsetNS: int64(i) * int64(20*time.Second), Session: "sample", Boot: "local", Kind: Direct4, CoreSource: "generation", Counters: f}
	}
	s[n-1].Counters.Passive.RTTUS = []uint32{150000, 110000, 120000}
	return s
}

func TestAlertWindowComparableOnly(t *testing.T) {
	now := time.Now().UTC()
	measure := func(s []Sample) *AlertEvidence {
		t.Helper()
		e, err := AlertWindow(t.Context(), s, now, now, nil)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	s := measuredWindow(now, 6)
	e := measure(s)
	if e == nil || e.MinUS != 110000 || e.MaxUS != 150000 || e.BaselineUS != 23000 || !e.LossFrom.Equal(s[2].At) || e.Positions != 180 || e.Missing != 9 || !e.RTTFrom.Equal(s[0].At) {
		t.Fatalf("quality %+v", e)
	}
	if e = measure(s[1:]); e == nil || e.BaselineUS != 0 {
		t.Fatal("short baseline")
	}
	for name, mutate := range map[string]func(*Sample){
		"unknown":          func(b *Sample) { b.Kind = Unknown },
		"idle":             func(b *Sample) { b.Kind = Idle },
		"wrong-generation": func(b *Sample) { b.Counters.Generation++ },
		"reset":            func(b *Sample) { b.Counters.Paths[0].RxPackets = 1 },
		"gap":              func(b *Sample) { b.GapBefore = true },
		"lost-event":       func(b *Sample) { b.EventGap = true },
		"capped":           func(b *Sample) { b.Counters.Passive.Limited = true },
		"wrong-clock":      func(b *Sample) { b.Received = b.At.Add(70 * time.Second) },
		"wrong-offset":     func(b *Sample) { b.Counters.Passive.SinceNS++ },
		"outside-window":   func(b *Sample) { b.Observed = b.At.Add(-time.Second) },
		"unattested":       func(b *Sample) { b.Counters.Changes = 1 },
	} {
		v := measuredWindow(now, 6)
		mutate(&v[4])
		if e := measure(v); e != nil && (e.BaselineUS > 0 || !e.LossFrom.IsZero()) {
			t.Fatalf("%s leaked %+v", name, e)
		}
	}
	s[5].Counters.Passive.Path = protocol.PathTypeDirectIPv6
	if e = measure(s); e == nil || !e.RTTFrom.IsZero() || e.LossFrom.IsZero() {
		t.Fatal("cross-path heartbeat or lost independent gap evidence")
	}
	if measure(append(slices.Clone(s), s[5])) != nil {
		t.Fatal("repeat timestamp")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := AlertWindow(ctx, s, now, now, nil); err == nil {
		t.Fatal("ignored cancellation")
	}
}

func TestAlertWindowRequiresIndependentTransitions(t *testing.T) {
	now := time.Now().UTC()
	s := recordedSignals(now)
	for _, permit := range []bool{false, true} {
		e, err := AlertWindow(t.Context(), s, now, now, func(a, b Sample) bool { return permit })
		if err != nil || e == nil || (e.Switches == 1) != permit || !e.StableFrom.Equal(s[2].At) {
			t.Fatal(e, err)
		}
	}
}
