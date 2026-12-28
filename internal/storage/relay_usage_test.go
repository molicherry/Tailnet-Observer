package storage

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"sync"
	"testing"
	"time"

	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

func usageObservation(t time.Time, in, out int64) d.Overview {
	r := d.Report{Node: "alpha", Revision: d.Hash("first"), Version: d.Version, State: "running", Since: 100, Checked: t.Unix(),
		Endpoint: "100.64.0.1:33433", Counters: &d.Counters{In: in, Out: out, Received: in / 100, Sent: out / 100}}
	return d.Overview{Now: t.Unix(), Nodes: []d.Node{{Report: r, Seen: t.Unix()}}}
}

func testUsage(t *testing.T, file string) *RelayUsage {
	t.Helper()
	m, err := OpenRelayUsage(t.Context(), file, d.Hash("reader"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	return m
}
func captureUsage(t *testing.T, m *RelayUsage, o d.Overview) RelayMonth {
	t.Helper()
	if err := m.Observe(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	return currentUsage(t, m, o)
}
func currentUsage(t *testing.T, m *RelayUsage, o d.Overview) RelayMonth {
	t.Helper()
	v, err := m.Months(t.Context(), o)
	if err != nil || len(v) != 1 {
		t.Fatalf("months %v %v", v, err)
	}
	return v[0]
}

func TestRelayMeterIntervals(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.sqlite")
	m := testUsage(t, path)
	at := time.Date(2026, 5, 2, 1, 0, 0, 0, time.UTC)
	step := func(seconds, value int64) d.Overview {
		return usageObservation(at.Add(time.Duration(seconds)*time.Second), value/2, value)
	}
	a := step(0, 1000)
	first := captureUsage(t, m, a)
	if first.Covered != 0 || first.Level != "unknown" || first.Budget.CycleDay != 1 {
		t.Fatal(first)
	}
	q := first.BudgetChange
	q.Budget.LimitGiB = 10
	if err := m.SetBudget(t.Context(), a, q); err != nil {
		t.Fatal(err)
	}
	if err := m.SetBudget(t.Context(), a, q); !errors.Is(err, ErrRelayChanged) {
		t.Fatal(err)
	}
	b := step(20, 1000)
	idle := captureUsage(t, m, b)
	if idle.Covered != 20 || idle.Level != "tracking" || idle.Out != 0 {
		t.Fatal(idle)
	}
	var got RelayMonth
	for i, item := range []struct {
		amount int64
		level  string
	}{
		{7<<30 - 1, "tracking"}, {7 << 30, "warning"}, {9 << 30, "critical"}, {10 << 30, "exceeded"}, {13 << 30, "exceeded"},
	} {
		b = step(int64(21+i), 1000+item.amount)
		got = captureUsage(t, m, b)
		again := captureUsage(t, m, b)
		if got != again || got.Level != item.level || got.Out != item.amount || got.Counted != item.amount || got.Percent > 100 {
			t.Fatal(got, again)
		}
	}
	q = got.BudgetChange
	q.Budget.Direction = "both"
	if err := m.SetBudget(t.Context(), b, q); err != nil {
		t.Fatal(err)
	}
	restored := testUsage(t, path)
	got = currentUsage(t, restored, b)
	if got.Version != 2 || got.Counted != got.In+got.Out || got.Covered != 25 || got.Level != "exceeded" {
		t.Fatal(got)
	}
	if db, err := OpenRelayUsage(t.Context(), path, d.Hash("someone else")); err == nil {
		t.Error("accepted a second receiver")
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}
	if !m.BoundTo(d.Hash("reader")) || m.BoundTo("") || m.BoundTo(d.Hash("another")) {
		t.Error("missing scope check")
	}
}

func TestRelayMeterContinuity(t *testing.T) {
	s := testUsage(t, filepath.Join(t.TempDir(), "usage"))
	start := time.Date(2026, 6, 10, 12, 20, 0, 0, time.UTC)
	step := func(at, rx, tx int64) d.Overview {
		return usageObservation(start.Add(time.Duration(at)*time.Second), rx, tx)
	}
	captureUsage(t, s, step(0, 100, 200))
	captureUsage(t, s, step(20, 400, 600))
	captureUsage(t, s, step(120, 500, 800)) // missing tick interval
	captureUsage(t, s, step(140, 600, 700)) // counter reset
	captureUsage(t, s, step(160, 650, 720))
	early := step(130, 1, 1)
	if err := s.Observe(t.Context(), early); err != nil {
		t.Fatal(err)
	}
	if future, err := s.Months(t.Context(), early); err != nil || len(future) != 0 {
		t.Fatal("clock rollback exposed a future snapshot", future, err)
	}
	captureUsage(t, s, step(180, 800, 860))
	down := step(190, 0, 0)
	down.Nodes[0].State = "stopped"
	down.Nodes[0].Counters = nil
	captureUsage(t, s, down)
	captureUsage(t, s, step(200, 820, 880))
	v := step(220, 900, 1100)
	v.Nodes[0].Since = 101
	cur := captureUsage(t, s, v)
	if cur.Covered != 40 || cur.In != 350 || cur.Out != 420 || cur.Gaps != 3 || cur.Resets != 2 {
		t.Fatal(cur)
	}
	v.Nodes[0].Revision = d.Hash("changed")
	if err := s.SetBudget(t.Context(), v, cur.BudgetChange); !errors.Is(err, ErrRelayChanged) {
		t.Fatal("reused old approval", err)
	}
	empty := captureUsage(t, s, v)
	if empty.Level != "unknown" || empty.Last != v.Now || empty.Covered != 0 || empty.Version != 0 {
		t.Fatal(empty)
	}
	stale := v
	stale.Now += 60
	if err := s.SetBudget(t.Context(), stale, empty.BudgetChange); !errors.Is(err, ErrRelayChanged) {
		t.Fatal("stale runner", err)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Observe(cancelled, v); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestRelayMeterShortMonthAndBoundaries(t *testing.T) {
	s := testUsage(t, filepath.Join(t.TempDir(), "usage"))
	boundary := time.Date(2028, 2, 29, 0, 0, 0, 0, time.FixedZone("", 345*60))
	a := usageObservation(boundary.Add(-time.Minute), 10, 30)
	q := captureUsage(t, s, a).BudgetChange
	q.Budget = RelayBudget{LimitGiB: 3, CycleDay: 31, Direction: "both", Offset: 345}
	if err := s.SetBudget(t.Context(), a, q); err != nil {
		t.Fatal(err)
	}
	b := usageObservation(boundary.Add(-10*time.Second), 60, 100)
	last := captureUsage(t, s, b)
	if last.End != boundary.Unix() || last.Counted != 120 || last.Covered != 50 {
		t.Fatal(last)
	}
	c := usageObservation(boundary.Add(10*time.Second), 85, 150)
	unknown := captureUsage(t, s, c)
	if unknown.Start != boundary.Unix() || unknown.End != boundary.Add(31*24*time.Hour).Unix() || unknown.Level != "unknown" {
		t.Fatal(unknown)
	}
	d1 := usageObservation(boundary.Add(30*time.Second), 110, 190)
	now := captureUsage(t, s, d1)
	if now.Covered != 20 || now.In != 25 || now.Out != 40 || now.Counted != 65 {
		t.Fatal(now)
	}
	// Changing the budget calendar does not destroy previous observations.
	q = now.BudgetChange
	q.Budget.CycleDay = 1
	if err := s.SetBudget(t.Context(), d1, q); err != nil {
		t.Fatal(err)
	}
	all := currentUsage(t, s, d1)
	if all.Covered != 90 || all.Counted != 260 {
		t.Fatal(all)
	}
	next := usageObservation(boundary.Add(38*24*time.Hour), 111, 191)
	later := captureUsage(t, s, next)
	if later.Covered != 0 || later.Level != "unknown" || later.Version != 2 {
		t.Fatal(later)
	}
	var count int
	if err := s.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM relay_slots").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestRelayMeterConcurrentUpdate(t *testing.T) {
	s := testUsage(t, filepath.Join(t.TempDir(), "usage"))
	o := usageObservation(time.Date(2026, 5, 5, 1, 0, 0, 0, time.UTC), 500, 200)
	q := captureUsage(t, s, o).BudgetChange
	var group sync.WaitGroup
	ok := make(chan bool, 16)
	for i := range 16 {
		group.Go(func() {
			copy := q
			copy.Budget.LimitGiB = int64(i + 1)
			err := s.SetBudget(t.Context(), o, copy)
			if err != nil && !errors.Is(err, ErrRelayChanged) {
				t.Error(err)
			}
			ok <- err == nil
			if err := s.Observe(t.Context(), o); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	close(ok)
	wins := 0
	for updated := range ok {
		if updated {
			wins++
		}
	}
	if wins != 1 || currentUsage(t, s, o).Version != 1 {
		t.Fatal(wins)
	}
}

func TestRelayMeterRestartBetweenReads(t *testing.T) {
	s := testUsage(t, filepath.Join(t.TempDir(), "usage"))
	at := time.Date(2026, 5, 2, 1, 0, 0, 0, time.UTC)
	captureUsage(t, s, usageObservation(at, 200, 200))
	cur := captureUsage(t, s, usageObservation(at.Add(20*time.Second), 300, 300))
	if !cur.Current || cur.Out != 100 {
		t.Fatal(cur)
	}
	for _, mutate := range []func(*d.Node){
		func(n *d.Node) { n.Since++ },
		func(n *d.Node) { n.Counters.In = 0 },
		func(n *d.Node) { n.Counters.Sent = 0 },
		func(n *d.Node) { n.Seen -= 12 },
		func(n *d.Node) { n.State, n.Counters = "stopped", nil },
	} {
		v := usageObservation(at.Add(25*time.Second), 400, 400)
		mutate(&v.Nodes[0])
		if got := currentUsage(t, s, v); got.Current || got.Out != 100 {
			t.Fatal(got)
		}
		if err := s.SetBudget(t.Context(), v, cur.BudgetChange); !errors.Is(err, ErrRelayChanged) {
			t.Fatal("stale reading authorized a change", err)
		}
	}
	if err := s.Observe(t.Context(), d.Overview{Now: at.Unix() + 27}); err != nil {
		t.Fatal(err)
	}
	v := usageObservation(at.Add(30*time.Second), 400, 400)
	if currentUsage(t, s, v).Current {
		t.Fatal("missing binding reactivated before fresh observation")
	}
	if got := captureUsage(t, s, v); !got.Current || got.Gaps != 1 || got.Out != 100 {
		t.Fatal(got)
	}
}

func TestRelayMeterCapacityDoesNotStarveOtherSites(t *testing.T) {
	s := testUsage(t, filepath.Join(t.TempDir(), "usage"))
	at := time.Date(2026, 1, 2, 0, 10, 0, 0, time.UTC)
	for batch := 0; batch < 4; batch++ {
		v := usageObservation(at, 20, 30)
		for i := 1; i < d.MaxNodes; i++ {
			v.Nodes = append(v.Nodes, v.Nodes[0])
		}
		for i := range v.Nodes {
			v.Nodes[i].Node = fmt.Sprintf("relay-%d", i)
			v.Nodes[i].Revision = d.Hash(batch)
		}
		if err := s.Observe(t.Context(), v); err != nil {
			t.Fatal(err)
		}
		at = at.Add(20 * time.Second)
	}
	v := usageObservation(at, 100, 200)
	n := v.Nodes[0]
	n.Node, n.Revision = "relay-1", d.Hash(3)
	v.Nodes = append(v.Nodes, n)
	if err := s.Observe(t.Context(), v); !errors.Is(err, errRelayCapacity) {
		t.Fatal(err)
	}
	months, err := s.Months(t.Context(), v)
	if err != nil || len(months) != 1 || months[0].Node != n.Node || months[0].Out != 170 || !months[0].Current {
		t.Fatal(months, err)
	}
}

func TestRelayBudgetRejects(t *testing.T) {
	valid := RelayBudget{Direction: "both", CycleDay: 1}
	for _, b := range []RelayBudget{{}, {-1, "out", 1, 0}, {1<<20 + 1, "out", 1, 0}, {1, "billing", 1, 0}, {1, "out", 0, 0}, {0, "out", 32, 0}, {10, "out", 5, 14}, {10, "out", 8, 855}, {10, "out", 8, -735}} {
		if b.Valid() {
			t.Error("unexpected budget", b)
		}
	}
	b := RelayMonth{Covered: 1, Out: math.MaxInt64, In: 1, BudgetChange: BudgetChange{Budget: valid}}
	if err := b.finish(); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	b.Budget.Direction = "out"
	b.Budget.LimitGiB = 1 << 20
	if err := b.finish(); err != nil || b.Percent != 100 || b.Level != "exceeded" {
		t.Fatal(b, err)
	}
}

func TestRelayUsageNeedsCurrentCheck(t *testing.T) {
	for _, cause := range []string{"expired", "missing", "ahead"} {
		t.Run(cause, func(t *testing.T) {
			db := testUsage(t, filepath.Join(t.TempDir(), "usage"))
			at := time.Date(2026, 2, 3, 4, 5, 0, 0, time.UTC)
			start := captureUsage(t, db, usageObservation(at, 100, 200))
			bad := usageObservation(at.Add(10*time.Second), 500, 600)
			n := &bad.Nodes[0]
			switch cause {
			case "expired":
				n.Checked -= int64(d.Fresh / time.Second)
			case "missing":
				n.Checked = 0
			case "ahead":
				n.Checked += 6
			}
			if err := db.SetBudget(t.Context(), bad, start.BudgetChange); !errors.Is(err, ErrRelayChanged) {
				t.Error("a heartbeat alone authorized a budget change")
			}
			if got := captureUsage(t, db, bad); got.Current || got.Last != at.Unix() || got.Covered != 0 || got.In != 0 || got.Out != 0 {
				t.Errorf("accounted for a stale observation: %+v", got)
			}
			if got := captureUsage(t, db, usageObservation(at.Add(20*time.Second), 700, 800)); !got.Current || got.Gaps != 1 || got.Covered != 0 || got.In != 0 || got.Out != 0 {
				t.Fatal("recovery bridged an unknown interval")
			}
			if got := captureUsage(t, db, usageObservation(at.Add(30*time.Second), 703, 804)); !got.Current || got.Gaps != 1 || got.Covered != 10 || got.In != 3 || got.Out != 4 {
				t.Fatal("could not resume from fresh baseline")
			}
		})
	}
}
