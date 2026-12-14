package diagnostics

import (
	"context"
	"errors"
	"math"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	p "github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func group() (Window, Binding, Binding) {
	d := Direction{"tail", "a", "core1", "b"}
	a, b := Session{"lite", "one", "1"}, Session{"full", "two", "1"}
	t := time.Unix(100, 0)
	return Window{d, t, t.Add(time.Minute), map[Session]p.AgentMode{a: p.AgentModeLite, b: p.AgentModeFull}},
		Binding{d, a, p.AgentModeLite}, Binding{d, b, p.AgentModeFull}
}

func TestSelection(t *testing.T) {
	w, l, f := group()
	a := Reading{l, p.CollectorSample{AgentID: l.Agent, Mode: l.Mode, Source: p.SourceObserved, PathType: p.PathTypeDirectIPv4, ObservedAt: w.End, Freshness: p.FreshnessFresh, Comparable: true, ValidWindow: true}}
	b := a
	b.Binding = f
	b.Sample.AgentID, b.Sample.Mode, b.Sample.PathType = f.Agent, f.Mode, p.PathTypePeerRelay
	check := func(expected string, outcome p.ArbitrationOutcome, rows ...Reading) {
		t.Helper()
		s := w.SelectPath(rows)
		if s.Outcome != outcome || (expected == "" && s.Primary != nil) || (expected != "" && (s.Primary == nil || s.Primary.AgentID != expected)) {
			t.Fatalf("wrong decision %+v", s)
		}
		slices.Reverse(rows)
		if !reflect.DeepEqual(s, w.SelectPath(rows)) {
			t.Fatal("unstable winner")
		}
	}
	check("full", p.ArbitrationConflict, a, b, a)
	c := b
	c.Sample.PathType = a.Sample.PathType
	check("full", p.ArbitrationDualCorroborated, a, c)
	c = b
	c.Sample.Comparable = false
	check("lite", p.ArbitrationConflict, c, a)
	check("", p.ArbitrationConflict, c)
	for _, invalidate := range []func(*Reading){
		func(r *Reading) { r.Core = "other" }, func(r *Reading) { r.ID = "retired" }, func(r *Reading) { r.Node = "new-login" },
		func(r *Reading) { r.Peer = "different" }, func(r *Reading) { r.Sample.Freshness = p.FreshnessStale },
		func(r *Reading) { r.Sample.ObservedAt = w.Start.Add(-1) }, func(r *Reading) { r.Sample.ObservedAt = w.End.Add(1) },
		func(r *Reading) { r.Sample.Source = p.SourceInferred }, func(r *Reading) { r.Sample.Mode = p.AgentModeEmbedded },
		func(r *Reading) { r.Sample.ValidWindow = false },
	} {
		x := b
		invalidate(&x)
		check("lite", p.ArbitrationSingleObserved, x, a)
		check("", "", x)
	}
}

func TestDeduplicateIntervals(t *testing.T) {
	w, l, f := group()
	k := p.CounterDedupKey{CounterSourceID: "actual", BootGeneration: 1, PeerID: "b", Direction: "tx", PathType: p.PathTypeDirectIPv4, Layer: "overlay"}
	pt := func(b Binding, seq uint64, s int, n uint64) CounterPoint {
		return CounterPoint{b, k, w.Start.Add(time.Duration(s) * time.Second), seq, n}
	}
	points := []CounterPoint{pt(l, 1, 0, 10), pt(l, 2, 10, 20), pt(l, 3, 20, 30), pt(f, 1, 0, 10), pt(f, 2, 10, 20), pt(f, 2, 10, 20), pt(f, 3, 20, 31),
		pt(f, 4, 30, 3), pt(f, 5, 40, 7), pt(l, 4, 35, 50), pt(l, 5, 45, 51), pt(l, 6, 55, 54)}
	run := func(v []CounterPoint) CounterResult {
		t.Helper()
		r, err := w.CounterDeltas(t.Context(), k, v, 20*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	// The reset creates a break. A continuous alternative is eligible only
	// from its own baseline and cannot be spliced into an overlapping range.
	result := run(points)
	if len(result.Intervals) != 5 || result.Intervals[0].Session != f.Session || result.Intervals[1].Bytes != 11 ||
		result.Conflicts != 1 || result.Overlaps != 3 || result.Breaks != 2 {
		t.Fatalf("unexpected series %+v", result)
	}
	for i, d := range result.Intervals {
		if i > 0 && result.Intervals[i-1].End.After(d.Start) {
			t.Fatal("overlap")
		}
	}
	slices.Reverse(points)
	if !reflect.DeepEqual(result, run(points)) {
		t.Fatal("arrival order changed deltas")
	}
	for _, mutate := range []func(*CounterPoint){
		func(c *CounterPoint) { c.Key.BootGeneration++ }, func(c *CounterPoint) { c.Key.Layer = "underlay" },
		func(c *CounterPoint) { c.Key.CounterSourceID = "other" }, func(c *CounterPoint) { c.Key.Direction = "rx" },
		func(c *CounterPoint) { c.ID = "retired" }, func(c *CounterPoint) { c.Core = "different" }, func(c *CounterPoint) { c.Sequence = 3 },
		func(c *CounterPoint) { c.At = w.End }, func(c *CounterPoint) { c.Bytes = 0 },
	} {
		end := pt(l, 2, 10, 11)
		mutate(&end)
		if len(run([]CounterPoint{pt(l, 1, 0, 10), end}).Intervals) > 0 {
			t.Fatal("crossed a boundary")
		}
	}
	conflict := []CounterPoint{pt(l, 1, 0, 0), pt(l, 2, 10, 2), pt(l, 2, 11, 1), pt(l, 3, 20, 5)}
	if r := run(conflict); r.Conflicts != 1 || len(r.Intervals) != 0 {
		t.Fatal("ambiguous sequence counted")
	}
	if r := run([]CounterPoint{pt(l, 1, 0, 0), pt(l, 2, 10, math.MaxUint64)}); r.Intervals[0].Bytes != math.MaxUint64 {
		t.Fatal("overflow")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := w.CounterDeltas(ctx, k, points, time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation")
	}
	k.CounterSourceID = ""
	if _, err := w.CounterDeltas(t.Context(), k, points, time.Minute); err == nil {
		t.Fatal("accepted unidentifiable source")
	}
}

func TestConcurrentIndependentReads(t *testing.T) {
	w, l, _ := group()
	k := p.CounterDedupKey{CounterSourceID: "one", BootGeneration: 1, PeerID: "b", Direction: "rx", PathType: p.PathTypeDirectIPv4, Layer: "magicsock"}
	points := []CounterPoint{{l, k, w.Start, 1, 10}, {l, k, w.End, 2, 11}}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if v, err := w.CounterDeltas(t.Context(), k, points, time.Minute); err != nil || len(v.Intervals) != 1 {
				t.Error("invalid concurrent read")
			}
		})
	}
	wg.Wait()
}
