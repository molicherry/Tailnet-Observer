//go:build integration && resourcelab

package lite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Time is synthetic. Each observation still goes through the real cursor,
// encoder, outbox transaction and persistent SQLite file. Track retained
// bytes and sampling times separately from the database under test.
func TestCoreOutboxCapacity(t *testing.T) {
	t.Run("linux-full", func(t *testing.T) { verifyCapacity(t, protocol.AgentModeFull, false) })
	t.Run("embedded", func(t *testing.T) { verifyCapacity(t, protocol.AgentModeEmbedded, false) })
	t.Run("small-full", func(t *testing.T) { verifyCapacity(t, protocol.AgentModeFull, true) })
}

type storedObservation struct {
	id     int64
	at     time.Time
	size   int64
	status protocol.OfflineCacheStatus
}

func verifyCapacity(t *testing.T, mode protocol.AgentMode, small bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Minute)
	defer cancel()
	n, f, agent, ns := labInput(t, 0)
	if small {
		n.Peers = n.Peers[:1]
		for id := range f.Peers {
			if id != n.Peers[0].PeerNodeID {
				delete(f.Peers, id)
			}
		}
	}
	if mode == protocol.AgentModeEmbedded {
		agent, ns = ingest.IdentityForMode(ns, f.Self, sha256.Sum256([]byte("synthetic-embedded")), mode)
		f.Revision = ingest.EmbeddedRevision
		f.Dials = &full.DialCounts{Failed: 1}
	}
	file := filepath.Join(t.TempDir(), "capacity.sqlite")
	q := testOutbox(t, ContinuousConfig{QueuePath: file, Namespace: ns, AgentID: agent})
	const total = 2881
	const retention = 24 * time.Hour
	const budget = int64(64) << 20
	if q.maxBytes != budget || protocol.DefaultDiskSpoolRetention != retention || sampleInterval != 30*time.Second {
		t.Fatal("unexpected default spool policy")
	}
	s := newSampler()
	s.start = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var used int64
	var firstLoss, expired, evicted, lossReports int
	var kept []storedObservation
	var now time.Time
	for i := 1; i <= total; i++ {
		now = s.start.Add(time.Duration(i-1) * sampleInterval)
		if f.Dials != nil {
			f.Dials.Total = uint64(2 * i)
		}
		b, err := makeLabBatch(s, q, n, f, now)
		if err != nil || b.Node.AgentMode != mode || b.IdempotencyKey.Sequence != uint64(i) {
			t.Fatal("unexpected observation", i)
		}
		d := b.Node.LatestDiagnostic
		startCount := len(kept)
		for len(kept) > 0 && !kept[0].at.After(now.Add(-retention)) {
			used -= kept[0].size
			kept = kept[1:]
			expired++
		}
		status := protocol.OfflineCacheEmpty
		if len(kept) > 0 {
			status = protocol.OfflineCacheBuffering
		}
		d.OfflineCacheStatus = status
		ordinary, err := encodePending(b)
		if err != nil {
			t.Fatal("initial encoding", i)
		}
		// Preview the space a same-size BLOB needs in an independent
		// rolled-back transaction. Include the longer gap marker.
		fileDrops := 0
		if !small {
			d.OfflineCacheStatus = protocol.OfflineCacheDegradedDropped
			marked, err := encodePending(b)
			if err != nil {
				t.Fatal("gap encoding", i)
			}
			fileDrops = previewPageLoss(t, ctx, q, now, len(ordinary), len(marked), budget)
		}
		wantGap := startCount != len(kept) || used+int64(len(ordinary)) > budget || fileDrops > 0
		if wantGap {
			status = protocol.OfflineCacheDegradedDropped
		}
		d.OfflineCacheStatus = protocol.OfflineCacheEmpty
		gap, err := q.record(ctx, now, b)
		if err != nil || gap != wantGap || d.OfflineCacheStatus != status {
			t.Fatalf("snapshot %d: gap=%t expected=%t status_match=%t error=%v", i, gap, wantGap, d.OfflineCacheStatus == status, err)
		}
		if gap {
			if firstLoss == 0 {
				firstLoss = i
			}
			lossReports++
		}
		raw, err := encodePending(b)
		if err != nil || len(raw) == 0 {
			t.Fatal("final encoding", i)
		}
		size := int64(len(raw))
		for len(kept) > 0 && (used+size > budget || fileDrops > 0) {
			fileDrops--
			used -= kept[0].size
			kept = kept[1:]
			evicted++
		}
		used += size
		kept = append(kept, storedObservation{int64(i), now, size, status})
		if stat, err := os.Stat(file); err != nil || stat.Size() > budget {
			t.Fatal("file limit after commit", i)
		}
		if i == firstLoss || i%480 == 0 || i == total {
			checkSpoolSummary(t, ctx, q, kept, used)
		}
	}
	if small {
		if expired != 1 || evicted != 0 || firstLoss != total || lossReports != 1 || len(kept) != total-1 {
			t.Fatal("small profile did not hit the 24h boundary exactly")
		}
	} else if expired != 0 || evicted == 0 || firstLoss <= 1 || firstLoss >= total || lossReports == 0 || len(kept)+evicted != total {
		t.Fatal("50-node profile did not exercise size eviction")
	}
	checkSpoolContents(t, ctx, q, kept)
	st, err := os.Stat(file)
	if err != nil || st.Size() < used {
		t.Fatal("cannot account for queue file")
	}
	if st.Size() > budget {
		t.Errorf("committed queue file exceeded the 64 MiB budget by %d bytes", st.Size()-budget)
	}
	t.Logf("LAB snapshots=%d peers=%d first_loss=%s expired=%d evicted=%d marked=%d retained=%d age=%s payload_B=%d sqlite_B=%d", total, len(n.Peers), time.Duration(firstLoss-1)*sampleInterval, expired, evicted, lossReports, len(kept), now.Sub(kept[0].at), used, st.Size())
	if err := q.acknowledge(ctx, 1); err != nil {
		t.Fatal("late ACK failed")
	}
	id, b, err := q.first(ctx, now)
	if err != nil || b == nil || id != kept[0].id || b.IdempotencyKey.Sequence != uint64(id) {
		t.Fatal("stale ACK changed the oldest retained snapshot")
	}
}

// Preview the physical layout without trusting the writer's reported gap,
// chosen IDs or accounting. SQLite stores zeroblob(N) in N payload bytes.
// There are no expired rows in the size-limited scenarios.
func previewPageLoss(t *testing.T, ctx context.Context, q *outbox, now time.Time, plain, marked int, budget int64) int {
	t.Helper()
	tx, err := q.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal("start footprint preview")
	}
	defer func() {
		if err := tx.Rollback(); err != nil {
			t.Error("rollback footprint preview")
		}
	}()
	if _, err := tx.ExecContext(ctx, "INSERT INTO pending(captured,payload) VALUES(?,zeroblob(?))", now.UnixNano(), plain); err != nil {
		t.Fatal("preview insert")
	}
	pragma := func(sql string) int64 {
		var value int64
		if err := tx.QueryRowContext(ctx, sql).Scan(&value); err != nil {
			t.Fatal("read preview geometry")
		}
		return value
	}
	page := pragma("PRAGMA page_size")
	used := func() int64 {
		return (pragma("PRAGMA page_count") - pragma("PRAGMA freelist_count")) * page
	}
	if used() <= budget {
		return 0
	}
	if _, err := tx.ExecContext(ctx, "UPDATE pending SET payload=zeroblob(?) WHERE id=last_insert_rowid()", marked); err != nil {
		t.Fatal("preview marker")
	}
	var removed int
	for used() > budget {
		if _, err := tx.ExecContext(ctx, "DELETE FROM pending WHERE id IN (SELECT id FROM pending ORDER BY id LIMIT 1)"); err != nil {
			t.Fatal("preview eviction")
		}
		if pragma("SELECT changes()") != 1 {
			t.Fatal("preview cannot retain the newest sample")
		}
		removed++
	}
	return removed
}

func checkSpoolSummary(t *testing.T, ctx context.Context, q *outbox, kept []storedObservation, used int64) {
	t.Helper()
	var oldest, newest, size int64
	var count int
	err := q.db.QueryRowContext(ctx, "SELECT min(id),max(id),count(*),sum(length(payload)) FROM pending").Scan(&oldest, &newest, &count, &size)
	if err != nil || count != len(kept) || oldest != kept[0].id || newest != kept[len(kept)-1].id || size != used || size > q.maxBytes {
		t.Fatal("retained range or encoded usage differs")
	}
}

func checkSpoolContents(t *testing.T, ctx context.Context, q *outbox, kept []storedObservation) {
	t.Helper()
	rows, err := q.db.QueryContext(ctx, "SELECT id,captured,payload FROM pending ORDER BY id")
	if err != nil {
		t.Fatal("cannot inspect cached records")
	}
	defer func() {
		if err := rows.Close(); err != nil {
			t.Error("close spool rows")
		}
	}()
	var i int
	for rows.Next() {
		var id, stamp int64
		var data []byte
		if err := rows.Scan(&id, &stamp, &data); err != nil || i >= len(kept) {
			t.Fatal("unexpected cached row")
		}
		k := kept[i]
		b, err := protocol.DecodeBatchJSON(bytes.NewReader(data))
		if err != nil || b == nil || !q.matches(b) || id != k.id || int64(len(data)) != k.size || stamp != k.at.UnixNano() || b.IdempotencyKey.Sequence != uint64(k.id) || !b.Node.LatestDiagnostic.CapturedAt.Equal(k.at) || b.Node.LatestDiagnostic.OfflineCacheStatus != k.status {
			t.Fatal("cached observation changed", i)
		}
		if digest, err := b.ComputeContentDigest(); err != nil || digest != b.PayloadSHA256 {
			t.Fatal("cached digest changed", i)
		}
		i++
	}
	if rows.Err() != nil || i != len(kept) {
		t.Fatal("incomplete queue readback")
	}
}
