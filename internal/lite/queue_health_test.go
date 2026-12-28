package lite

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestQueueHealthCountsOnlyCommittedEvictions(t *testing.T) {
	cfg, node := continuousFixture(t)
	ctx := t.Context()
	q := testOutbox(t, cfg)
	s := newSampler()
	now := time.Now()
	add := func() *protocol.TelemetryBatch {
		t.Helper()
		now = now.Add(sampleInterval)
		b := s.batch(q, node, now)
		if _, err := q.record(ctx, now, b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	check := func(want *protocol.TelemetryBatch, pending, lost uint32) int64 {
		t.Helper()
		id, b, h, err := q.firstForReport(ctx, now)
		if err != nil || b == nil || b.BatchID != want.BatchID || h == nil || *h != (protocol.QueueHealth{Pending: pending, Discarded: lost}) {
			t.Fatalf("head or counters do not match (%d, %d): %v, %v", pending, lost, h, err)
		}
		return id
	}
	first, second := add(), add()
	id := check(first, 1, 0)
	if err := q.acknowledge(ctx, id); err != nil {
		t.Fatal(err)
	}
	late := check(second, 0, 0)
	raw, err := encodePending(second)
	if err != nil {
		t.Fatal(err)
	}
	limit := q.maxBytes
	q.maxBytes = int64(len(raw)) + 128
	third := add()
	check(third, 0, 1)
	if err := q.acknowledge(ctx, late); err != nil {
		t.Fatal(err)
	}
	check(third, 0, 1)
	q.maxBytes = 1
	add()
	q.maxBytes = limit
	check(third, 0, 2)
	add()
	check(third, 1, 2)

	now = now.Add(protocol.DefaultDiskSpoolRetention)
	if id, b, h, err := q.firstForReport(ctx, now); err != nil || b != nil || id != 0 || h != nil {
		t.Fatal("empty expired queue produced evidence")
	}
	current := add()
	check(current, 0, 4)
	q.discarded.Store(math.MaxUint32)
	check(current, 0, math.MaxUint32)
	for _, sampleOverflow := range []bool{false, true} {
		q.discarded.Store(math.MaxUint32 + 1)
		if sampleOverflow {
			q.discarded.Store(0)
			q.sampleFailures.Store(math.MaxUint32 + 1)
		}
		if _, b, h, err := q.firstForReport(ctx, now); err != nil || b == nil || b.BatchID != current.BatchID || h != nil {
			t.Fatal("counter overflow changed the batch or wrapped")
		}
	}
	if err := q.close(); err != nil {
		t.Fatal(err)
	}
	q = testOutbox(t, cfg)
	check(current, 0, 0)
}

func TestQueueHealthFailedSampleNotCancellationOrClockGap(t *testing.T) {
	cfg, node := continuousFixture(t)
	q := testOutbox(t, cfg)
	s := newSampler()
	ctx := t.Context()
	cfg.Notify = func(string) {}
	collect := cfg.Collect
	cfg.Collect = func(context.Context) (protocol.NodeSnapshot, error) {
		return protocol.NodeSnapshot{}, errors.New("synthetic status error")
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.sample(stopped, q, &cfg); !errors.Is(err, context.Canceled) {
		t.Fatal("capture did not stop")
	}
	if err := s.sample(ctx, q, &cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Collect = collect
	if err := s.sample(ctx, q, &cfg); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(3 * sampleInterval)
	if gap, err := q.record(ctx, later, s.batch(q, node, later)); !gap || err != nil {
		t.Fatal("missed interval did not signal a gap")
	}
	_, b, h, err := q.firstForReport(ctx, later)
	if err != nil || b == nil || b.Node.LatestDiagnostic.OfflineCacheStatus != protocol.OfflineCacheDegradedDropped ||
		h == nil || *h != (protocol.QueueHealth{Pending: 1, SampleFailures: 1}) {
		t.Fatal("incorrect counters after canceled, failed and missed attempts", h, err)
	}
}

func TestQueueHealthConcurrentHeadRead(t *testing.T) {
	cfg, node := continuousFixture(t)
	q := testOutbox(t, cfg)
	s := newSampler()
	ctx := t.Context()
	now := time.Now()
	first := s.batch(q, node, now)
	if _, err := q.record(ctx, now, first); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 16 {
			_, b, h, err := q.firstForReport(ctx, now)
			if err != nil || b == nil || b.BatchID != first.BatchID || h == nil || h.Pending > 8 || h.Discarded != 0 || h.SampleFailures != 0 {
				t.Error("inconsistent queue head during append")
				return
			}
		}
	}()
	defer wg.Wait()
	for i := 1; i <= 8; i++ {
		at := now.Add(time.Duration(i) * sampleInterval)
		if _, err := q.record(ctx, at, s.batch(q, node, at)); err != nil {
			t.Fatal(err)
		}
	}
}
