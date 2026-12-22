package history

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

var end = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

func series(start time.Time, kinds ...Kind) []Sample {
	samples := make([]Sample, len(kinds))
	for i, k := range kinds {
		d := time.Duration(i) * 30 * time.Second
		at := start.Add(d)
		samples[i] = Sample{At: at, Received: at.Add(2 * time.Second), Session: "s", Boot: "b", Sequence: int64(i + 1), OffsetNS: int64(d), Kind: k}
		if k.known() {
			samples[i].Observed = at
		}
	}
	return samples
}

func read(t *testing.T, samples []Sample) Report {
	t.Helper()
	result, err := Build(t.Context(), samples, end, false)
	if err != nil {
		t.Fatal(err)
	}
	check := func(bucket Durations, width time.Duration) {
		t.Helper()
		sum := int64(0)
		for _, v := range bucket {
			if v < 0 {
				t.Fatal("negative time")
			}
			sum += v
		}
		if sum != width.Milliseconds() {
			t.Fatalf("time mismatch: %v", bucket)
		}
	}
	check(result.Totals, Window)
	if len(result.Hours) != 24 || len(result.Minutes) != 60 {
		t.Fatal("missing buckets")
	}
	for _, b := range result.Hours {
		check(b, time.Hour)
	}
	for _, b := range result.Minutes {
		check(b, time.Minute)
	}
	return result
}

func TestObservedChangesAndGaps(t *testing.T) {
	points := series(end.Add(-10*time.Minute), Direct4, Direct4, PeerRelay, PeerRelay, Direct6, Direct6, DERP, DERP, Mixed, Mixed, Idle, Idle, Unknown, Unknown, ActiveUnknown, ActiveUnknown)
	r := read(t, points)
	for _, k := range []Kind{Direct4, Direct6, PeerRelay, DERP, Mixed, Idle} {
		if r.Totals[k] != 30000 {
			t.Fatalf("duration %s: %v", k, r.Totals)
		}
	}
	if r.Samples != 16 || r.Totals.KnownMS() != 150000 || r.Totals[ActiveUnknown] != 150000 || r.Totals[Unknown] != 120000 ||
		r.Totals[Gap] != Window.Milliseconds()-450000 {
		t.Fatalf("double counted transitions or gaps: %v", r.Totals)
	}
	if r.ChangeCount != 4 || len(r.Changes) != 4 || r.Changes[0].From != Direct4 || r.Changes[0].To != PeerRelay ||
		!r.Changes[0].At.Equal(points[2].At) || !r.Changes[0].Previous.Equal(points[1].At) ||
		r.Changes[1].ReturnAfterMS == nil || *r.Changes[1].ReturnAfterMS != 60000 || r.Changes[3].ReturnAfterMS != nil {
		t.Fatalf("unexpected selected path changes: %+v", r.Changes)
	}
	if r.Minutes[59][Gap] != 60000 {
		t.Fatal("extrapolated a terminal sample")
	}
}

func TestUnobservedIntervals(t *testing.T) {
	tests := map[string]func(*Sample){
		"lost":              func(p *Sample) { p.GapBefore = true },
		"sequence":          func(p *Sample) { p.Sequence++ },
		"session":           func(p *Sample) { p.Session = "other" },
		"boot":              func(p *Sample) { p.Boot = "other" },
		"clock-step":        func(p *Sample) { p.OffsetNS -= int64(3 * time.Second) },
		"regression":        func(p *Sample) { p.OffsetNS = -1 },
		"reset":             func(p *Sample) { p.OffsetNS = 0 },
		"missing-peer":      func(p *Sample) { p.Kind = "" },
		"omitted":           func(p *Sample) { p.Omitted = true },
		"future-at-receipt": func(p *Sample) { p.Received = p.At.Add(-31 * time.Second) },
		"too-old": func(p *Sample) {
			p.At = p.At.Add(30 * time.Second)
			p.OffsetNS += int64(30 * time.Second)
			p.Received = p.At
		},
	}
	for name, edit := range tests {
		t.Run(name, func(t *testing.T) {
			p := series(end.Add(-5*time.Minute), Direct6, Direct6)
			edit(&p[1])
			r := read(t, p)
			if r.Totals[Gap] != Window.Milliseconds() || r.ChangeCount != 0 {
				t.Fatal("bridged a discontinuity")
			}
		})
	}
	late := series(end.Add(-5*time.Hour), Direct4, Direct4)
	for i := range late {
		late[i].Received = late[i].At.Add(2 * time.Hour)
	}
	r := read(t, late)
	if r.Totals[Direct4] != 30000 || r.ClockLead != 0 || r.Excluded != 0 {
		t.Fatal("offline delivery mistaken for a clock step")
	}
	late[0].Observed = late[0].At.Add(-30 * time.Second)
	if got := read(t, late); got.Totals.KnownMS() != 0 || got.Totals[ActiveUnknown] != 30000 {
		t.Fatal("used an expired observation")
	}
	late[0].Observed = late[0].At.Add(time.Millisecond)
	if read(t, late).Totals.KnownMS() != 0 {
		t.Fatal("path observation after capture")
	}
}

func TestClippingAndMonotonicTime(t *testing.T) {
	if read(t, nil).Totals[Gap] != Window.Milliseconds() {
		t.Fatal("invented samples")
	}
	for _, tc := range []struct {
		offset      time.Duration
		first, last int
	}{
		{-Window - 10*time.Second, 0, 0},
		{-time.Hour - 10*time.Second, 22, 23},
	} {
		r := read(t, series(end.Add(tc.offset), Direct4, Direct4))
		if tc.first == tc.last {
			if r.Totals[Direct4] != 20000 || r.Hours[0][Direct4] != 20000 || r.Samples != 1 {
				t.Fatal("left boundary not clipped")
			}
		} else if r.Hours[22][Direct4] != 10000 || r.Hours[23][Direct4] != 20000 || r.Minutes[0][Direct4] != 20000 {
			t.Fatal("split interval not attributed exactly once")
		}
	}
	p := series(end.Add(-30*time.Second), Direct6, Direct6)
	p[1].OffsetNS -= int64(250 * time.Millisecond)
	p[1].Received = end.Add(-500 * time.Millisecond)
	if r := read(t, p); r.Totals[Direct6] != 29750 || r.ClockLead != 1 {
		t.Fatal("wrong duration or clock flag")
	}
	p[1].At = end.Add(time.Millisecond)
	if r := read(t, p); r.Totals.KnownMS() != 0 || r.Samples != 1 {
		t.Fatal("extrapolated future sample")
	}
}

func TestWindowKeepsFractionalEdges(t *testing.T) {
	ctx := t.Context()
	split := func(until time.Time) Report {
		t.Helper()
		start := until.Add(-2 * time.Hour)
		points := series(until.Add(-time.Hour-20*time.Second-500*time.Microsecond), Direct4, Direct4)
		r, err := BuildWindow(ctx, points, start, until, false, false)
		if err != nil || !r.Start.Equal(start) || !r.End.Equal(until) || r.Samples != 2 || r.Totals[Direct4] != 30000 {
			t.Fatal("lost query precision or counted a partial pair", err)
		}
		return r
	}
	a, b := split(end), split(end.Add(750*time.Microsecond))
	if !reflect.DeepEqual(a.Hours, b.Hours) || !reflect.DeepEqual(a.Minutes, b.Minutes) {
		t.Fatal("shifting all instants moved coverage between buckets")
	}
	if _, err := BuildWindow(ctx, nil, end.Add(-time.Hour), end.Add(time.Nanosecond), false, false); err == nil {
		t.Fatal("a fractional extra nanosecond must not become a whole hour")
	}
}

func TestTransitionsAreBoundedAndNeedEvidence(t *testing.T) {
	p := series(end.Add(-4*time.Minute), PeerRelay, Direct4, PeerRelay, Unknown, PeerRelay, Direct6)
	r := read(t, p)
	if len(r.Changes) != 3 {
		t.Fatal("inferred change across unknown time")
	}
	for _, e := range r.Changes {
		if e.ReturnAfterMS != nil {
			t.Fatal("inferred a recovery without continuous evidence")
		}
	}
	kinds := make([]Kind, 120)
	for i := range kinds {
		kinds[i] = []Kind{Direct4, Direct6}[i%2]
	}
	p = series(end.Add(-time.Hour), kinds...)
	r = read(t, p)
	if r.ChangeCount != 119 || len(r.Changes) != 100 || r.Changes[0].At != p[20].At || r.Totals.KnownMS() != 0 {
		t.Fatal("wrong event limit or guessed switch time")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Build(ctx, p, end, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}
