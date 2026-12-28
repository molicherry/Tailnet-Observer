package lite

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Use a tiny page budget without reducing the independent payload ceiling.
// Then a later ACK can race with eviction of the original row by ID.
func TestOutboxFileLimit(t *testing.T) {
	ctx := t.Context()
	cfg, node := continuousFixture(t)
	q := testOutbox(t, cfg)
	var page, pages int64
	if q.db.QueryRowContext(ctx, "PRAGMA page_size").Scan(&page) != nil ||
		q.db.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pages) != nil ||
		page <= 0 || pages <= 0 || q.maxPages != protocol.DefaultDiskSpoolBytes/page {
		t.Fatal("queue geometry")
	}
	// Leave room to split the root page and preserve several observations.
	q.maxPages = pages + 4
	s := newSampler()
	now := time.Now()
	var firstLoss, last int64
	for i := int64(1); i <= 50; i++ {
		now = now.Add(sampleInterval)
		b := s.batch(q, node, now)
		gap, err := q.record(ctx, now, b)
		if err != nil {
			t.Fatal("write", i, err)
		}
		if st, err := os.Stat(cfg.QueuePath); err != nil || st.Size() > q.maxPages*page {
			t.Fatal("queue file exceeded limit", i)
		}
		var oldest, count, used int64
		if err := q.db.QueryRowContext(ctx, "SELECT min(id),count(*),sum(length(payload)) FROM pending").Scan(&oldest, &count, &used); err != nil || oldest+count != i+1 || used >= q.maxBytes {
			t.Fatal("unexpected retained prefix or payload pressure")
		}
		if q.discarded.Load() != uint64(i-count) {
			t.Fatal("page limit counted rolled back or duplicate evictions", i)
		}
		if gap != (last != 0 && oldest > last) || gap != (b.Node.LatestDiagnostic.OfflineCacheStatus == protocol.OfflineCacheDegradedDropped) {
			t.Fatal("incorrect loss signal", i)
		}
		last = oldest
		if gap {
			firstLoss = i
			break
		}
	}
	if firstLoss < 3 || last <= 1 || last >= firstLoss {
		t.Fatal("file pressure did not evict the prefix")
	}
	if err := q.close(); err != nil {
		t.Fatal(err)
	}
	q = testOutbox(t, cfg)
	if err := q.acknowledge(ctx, 1); err != nil {
		t.Fatal(err)
	}
	for i := last; i <= firstLoss; i++ {
		id, b, err := q.first(ctx, now)
		if err != nil || b == nil || id != i || b.IdempotencyKey.Sequence != uint64(i) ||
			(b.Node.LatestDiagnostic.OfflineCacheStatus == protocol.OfflineCacheDegradedDropped) != (i == firstLoss) {
			t.Fatal("wrong queue order, digest or gap after reopen", i)
		}
		if err := q.acknowledge(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if id, b, err := q.first(ctx, now); err != nil || b != nil || id != 0 {
		t.Fatal("queue not empty")
	}
}

func TestOutboxLimitFailureRollsBack(t *testing.T) {
	ctx := t.Context()
	cfg, node := continuousFixture(t)
	q := testOutbox(t, cfg)
	s := newSampler()
	now := time.Now()
	original := s.batch(q, node, now)
	if gap, err := q.record(ctx, now, original); err != nil || gap {
		t.Fatal("initial record")
	}
	// Impossible even after all previous rows have been evicted. Neither
	// removal, sequence allocation nor binding update may be committed.
	q.maxPages = 1
	later := now.Add(sampleInterval)
	if _, err := q.record(ctx, later, s.batch(q, node, later)); !errors.Is(err, errOutbox) {
		t.Fatal("impossible limit accepted")
	}
	if q.discarded.Load() != 0 {
		t.Fatal("rolled back page evictions counted")
	}
	if err := q.close(); err != nil {
		t.Fatal(err)
	}
	q = testOutbox(t, cfg)
	id, b, err := q.first(ctx, later)
	if err != nil || id != 1 || b == nil || b.BatchID != original.BatchID || b.Node.LatestDiagnostic.OfflineCacheStatus != protocol.OfflineCacheEmpty {
		t.Fatal("rollback did not restore the queue")
	}
	var stamp, count int64
	if err := q.db.QueryRowContext(ctx, "SELECT last_sample,(SELECT count(*) FROM pending) FROM binding WHERE id=1").Scan(&stamp, &count); err != nil || stamp != now.UnixNano() || count != 1 {
		t.Fatal("binding or pending rows changed")
	}
	if gap, err := q.record(ctx, later.Add(sampleInterval), s.batch(q, node, later.Add(sampleInterval))); err != nil || !gap {
		t.Fatal("missed sample was not signalled")
	}
	if err := q.acknowledge(ctx, id); err != nil {
		t.Fatal(err)
	}
	id, b, err = q.first(ctx, later.Add(sampleInterval))
	if err != nil || id != 2 || b == nil || b.IdempotencyKey.Sequence != 3 || b.Node.LatestDiagnostic.OfflineCacheStatus != protocol.OfflineCacheDegradedDropped {
		t.Fatal("post-rollback sample")
	}
}
