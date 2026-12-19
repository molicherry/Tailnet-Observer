//go:build integration && resourcelab && soaklab && (windows || linux)

package phase3_test

import (
	"context"
	"errors"
	"flag"
	"net"
	"sync"
	"testing"
	"time"
)

// The short diagnostic is opt-in. It does not change the twelve-hour run
// or retain requests, addresses, responses or OS error messages.
var traceShortDials = flag.Bool("trace-short-dials", false, "report recent completed test dials on unexpected short-run backlog")

type dialObservation struct {
	number         int64
	finished, took time.Duration
	result         string
}

type dialWindow struct {
	mu    sync.Mutex
	total int64
	last  [8]dialObservation
}

func dialResult(err error) string {
	result := "other"
	switch {
	case err == nil:
		result = "ok"
	case errors.Is(err, nativeTimeout):
		result = "os_timeout"
	case errors.Is(err, context.DeadlineExceeded):
		result = "deadline"
	case errors.Is(err, context.Canceled):
		result = "canceled"
	}
	return result
}

func (d *dialWindow) record(finished, took time.Duration, err error) {
	result := dialResult(err)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.total++
	copy(d.last[:], d.last[1:])
	d.last[len(d.last)-1] = dialObservation{d.total, finished, took, result}
}

func (d *dialWindow) snapshot() []dialObservation {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := min(int64(len(d.last)), d.total)
	return append([]dialObservation(nil), d.last[int64(len(d.last))-n:]...)
}

func (w *mixWriter) trackDials(start time.Time, trace bool) {
	w.a.onConnect = w.connected
	if !trace {
		return
	}
	w.recent = new(dialWindow)
	w.a.onConnect = func(elapsed time.Duration, err error) {
		w.recent.record(time.Since(start), elapsed, err)
		w.connected(elapsed, err)
	}
}

func (w *mixWriter) logWindow(t *testing.T, b backlog) {
	t.Helper()
	if w.recent == nil || b.count == 0 {
		return
	}
	latest := w.recent.snapshot()
	t.Logf("writer=%d sampled=%d oldest_pending_ms=%d recent_dials=%d", w.p.in.Index, w.a.reads.Load(),
		time.Since(time.Unix(0, b.oldest)).Milliseconds(), len(latest))
	for _, e := range latest {
		t.Logf("writer=%d dial_number=%d finished_us=%d duration_us=%d result=%s",
			w.p.in.Index, e.number, e.finished.Microseconds(), e.took.Microseconds(), e.result)
	}
}

func TestShortDialWindow(t *testing.T) {
	w := mixWriter{a: new(instrument)}
	w.trackDials(time.Now(), false)
	w.a.onConnect(time.Second, nativeTimeout)
	if w.recent != nil || w.snapshot().SystemTimeout != 1 {
		t.Fatal("disabled tracer changed counters or retained a trace")
	}
	w.trackDials(time.Now(), true)
	if len(w.recent.snapshot()) != 0 {
		t.Fatal("nonempty initial window")
	}
	for i, err := range []error{nil, &net.OpError{Op: "dial", Err: nativeTimeout}, context.DeadlineExceeded, context.Canceled, errors.New("private-marker")} {
		w.a.onConnect(time.Duration(i)*time.Millisecond, err)
	}
	first := w.recent.snapshot()
	if len(first) != 5 || w.snapshot().Connects != 6 || w.snapshot().Rejected != 5 {
		t.Fatal("trace affected totals")
	}
	for i, want := range []string{"ok", "os_timeout", "deadline", "canceled", "other"} {
		if first[i].number != int64(i+1) || first[i].result != want || first[i].took != time.Duration(i)*time.Millisecond {
			t.Fatal("incorrect or unredacted connection outcome")
		}
	}
	for range 12 {
		w.a.onConnect(time.Millisecond, nil)
	}
	last := w.recent.snapshot()
	if len(last) != 8 || last[0].number != 10 || last[7].number != 17 || first[0].number != 1 {
		t.Fatal("unbounded, unordered or shared window")
	}
}

func TestConcurrentShortDialWindow(t *testing.T) {
	var d dialWindow
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			for range 64 {
				d.record(time.Second, time.Millisecond, nil)
				s := d.snapshot()
				if len(s) < 1 || len(s) > 8 || s[len(s)-1].number-s[0].number != int64(len(s)-1) {
					t.Error("inconsistent dial window")
					return
				}
			}
		})
	}
	group.Wait()
	if got := d.snapshot(); len(got) != 8 || got[7].number != 512 {
		t.Fatal("lost dial records")
	}
}
