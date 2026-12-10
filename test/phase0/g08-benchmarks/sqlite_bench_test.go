package g08benchmarks_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

const baselineSchemaSQL = `
CREATE TABLE IF NOT EXISTS nodes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	node_id TEXT NOT NULL UNIQUE,
	tailnet_id TEXT NOT NULL,
	name TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS links (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	source_node_id TEXT NOT NULL,
	target_node_id TEXT NOT NULL,
	UNIQUE(source_node_id, target_node_id)
);

CREATE TABLE IF NOT EXISTS link_samples (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	link_id INTEGER NOT NULL,
	observed_at_ms INTEGER NOT NULL,
	received_at_ms INTEGER NOT NULL,
	path_type TEXT NOT NULL,
	activity TEXT NOT NULL,
	rtt_ms REAL NOT NULL,
	tx_bytes INTEGER NOT NULL,
	rx_bytes INTEGER NOT NULL,
	priority INTEGER NOT NULL DEFAULT 1,
	payload_tag TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_link_samples_observed ON link_samples(observed_at_ms);
CREATE INDEX IF NOT EXISTS idx_link_samples_prio_obs ON link_samples(priority, observed_at_ms);
CREATE INDEX IF NOT EXISTS idx_link_samples_link_obs ON link_samples(link_id, observed_at_ms);

CREATE TABLE IF NOT EXISTS events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	agent_id TEXT NOT NULL,
	instance_id TEXT NOT NULL,
	session_id TEXT NOT NULL,
	sequence INTEGER NOT NULL,
	observed_at_ms INTEGER NOT NULL,
	received_at_ms INTEGER NOT NULL,
	source_node_id TEXT NOT NULL,
	target_node_id TEXT NOT NULL,
	event_type TEXT NOT NULL,
	path_type TEXT NOT NULL,
	confidence TEXT NOT NULL,
	priority INTEGER NOT NULL DEFAULT 2,
	UNIQUE(agent_id, instance_id, session_id, sequence)
);

CREATE INDEX IF NOT EXISTS idx_events_observed ON events(observed_at_ms);

CREATE TABLE IF NOT EXISTS audit_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	created_at_ms INTEGER NOT NULL,
	actor TEXT NOT NULL,
	action TEXT NOT NULL,
	detail TEXT NOT NULL
);
`

func sqliteDSN(dbPath string) string {
	return fmt.Sprintf(
		"file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)",
		filepath.ToSlash(dbPath),
	)
}

func openBenchDB(tb testing.TB, dbPath string) (writer *sql.DB, reader *sql.DB) {
	tb.Helper()

	// auto_vacuum=INCREMENTAL must be enabled on a fresh DB before creating any tables.
	initDB, err := sql.Open("sqlite", fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)", filepath.ToSlash(dbPath)))
	if err != nil {
		tb.Fatalf("open init sqlite db: %v", err)
	}
	initDB.SetMaxOpenConns(1)

	pragmas := []string{
		"PRAGMA auto_vacuum = INCREMENTAL;",
		"PRAGMA journal_mode = WAL;",
		"PRAGMA synchronous = NORMAL;",
		"PRAGMA busy_timeout = 5000;",
		"PRAGMA foreign_keys = ON;",
	}
	for _, p := range pragmas {
		if _, err := initDB.Exec(p); err != nil {
			_ = initDB.Close()
			tb.Fatalf("exec %q: %v", p, err)
		}
	}

	var autoVac int
	if err := initDB.QueryRow("PRAGMA auto_vacuum;").Scan(&autoVac); err != nil {
		_ = initDB.Close()
		tb.Fatalf("query auto_vacuum: %v", err)
	}
	if autoVac != 2 { // 2 = INCREMENTAL
		_ = initDB.Close()
		tb.Fatalf("expected PRAGMA auto_vacuum=2 (INCREMENTAL), got %d", autoVac)
	}

	var journalMode string
	if err := initDB.QueryRow("PRAGMA journal_mode;").Scan(&journalMode); err != nil {
		_ = initDB.Close()
		tb.Fatalf("query journal_mode: %v", err)
	}
	if journalMode != "wal" {
		_ = initDB.Close()
		tb.Fatalf("expected PRAGMA journal_mode=wal, got %q", journalMode)
	}

	if _, err := initDB.Exec(baselineSchemaSQL); err != nil {
		_ = initDB.Close()
		tb.Fatalf("create baseline schema: %v", err)
	}
	if err := initDB.Close(); err != nil {
		tb.Fatalf("close init db: %v", err)
	}

	writer, err = sql.Open("sqlite", sqliteDSN(dbPath))
	if err != nil {
		tb.Fatalf("open writer db: %v", err)
	}
	writer.SetMaxOpenConns(1)

	reader, err = sql.Open("sqlite", sqliteDSN(dbPath))
	if err != nil {
		_ = writer.Close()
		tb.Fatalf("open reader db: %v", err)
	}
	reader.SetMaxOpenConns(4)

	tb.Cleanup(func() {
		_ = reader.Close()
		_ = writer.Close()
	})
	return writer, reader
}

// seedBaselineTopology populates 50 logical nodes and 100 active links (10 clients x 10 links) per PRD 12.1.
func seedBaselineTopology(tb testing.TB, writer *sql.DB) []int64 {
	tb.Helper()
	tx, err := writer.Begin()
	if err != nil {
		tb.Fatalf("begin topology seed: %v", err)
	}

	for i := 1; i <= 50; i++ {
		if _, err := tx.Exec(
			`INSERT OR IGNORE INTO nodes(node_id, tailnet_id, name) VALUES (?, 'tn_bench', ?)`,
			fmt.Sprintf("node_%03d", i),
			fmt.Sprintf("node-%03d.example.ts", i),
		); err != nil {
			_ = tx.Rollback()
			tb.Fatalf("insert node %d: %v", i, err)
		}
	}

	linkIDs := make([]int64, 0, 100)
	for client := 1; client <= 10; client++ {
		for peer := 1; peer <= 10; peer++ {
			targetIdx := 10 + ((client-1)*4 + peer)
			if targetIdx > 50 {
				targetIdx = 11 + (targetIdx % 40)
			}
			src := fmt.Sprintf("node_%03d", client)
			dst := fmt.Sprintf("node_%03d", targetIdx)
			if src == dst {
				dst = "node_050"
			}
			res, err := tx.Exec(
				`INSERT INTO links(source_node_id, target_node_id) VALUES (?, ?)`,
				src, dst,
			)
			if err != nil {
				_ = tx.Rollback()
				tb.Fatalf("insert link (%s -> %s): %v", src, dst, err)
			}
			id, err := res.LastInsertId()
			if err != nil {
				_ = tx.Rollback()
				tb.Fatalf("last insert id: %v", err)
			}
			linkIDs = append(linkIDs, id)
		}
	}
	if err := tx.Commit(); err != nil {
		tb.Fatalf("commit topology seed: %v", err)
	}
	return linkIDs
}

func insertSampleBatch(writer *sql.DB, linkIDs []int64, baseObsMs int64, seqStart uint64, samplesPerBatch, eventsPerBatch int, prio int) error {
	tx, err := writer.Begin()
	if err != nil {
		return err
	}

	stmtSample, err := tx.Prepare(`INSERT INTO link_samples(link_id, observed_at_ms, received_at_ms, path_type, activity, rtt_ms, tx_bytes, rx_bytes, priority, payload_tag) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmtSample.Close()

	for i := 0; i < samplesPerBatch; i++ {
		lid := linkIDs[i%len(linkIDs)]
		pathType := "direct_ipv4"
		if i%4 == 0 {
			pathType = "derp"
		}
		if _, err := stmtSample.Exec(
			lid,
			baseObsMs+int64(i),
			baseObsMs+int64(i)+15,
			pathType,
			"active",
			12.5+float64(i%20),
			int64(4096+i*64),
			int64(8192+i*32),
			prio,
			"obs-batch",
		); err != nil {
			_ = tx.Rollback()
			return err
		}
	}

	if eventsPerBatch > 0 {
		stmtEvt, err := tx.Prepare(`INSERT INTO events(agent_id, instance_id, session_id, sequence, observed_at_ms, received_at_ms, source_node_id, target_node_id, event_type, path_type, confidence, priority) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		defer stmtEvt.Close()

		for j := 0; j < eventsPerBatch; j++ {
			clientIdx := (j % 10) + 1
			if _, err := stmtEvt.Exec(
				fmt.Sprintf("ag_%02d", clientIdx),
				fmt.Sprintf("inst_%02d", clientIdx),
				"sess_01",
				int64(seqStart)+int64(j),
				baseObsMs+int64(j),
				baseObsMs+int64(j)+15,
				fmt.Sprintf("node_%03d", clientIdx),
				fmt.Sprintf("node_%03d", 20+j),
				"path.changed",
				"direct_ipv4",
				"high",
				2,
			); err != nil {
				_ = tx.Rollback()
				return err
			}
		}
	}

	return tx.Commit()
}

func fileSizeBytes(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return fi.Size()
}

func percentileDuration(samples []time.Duration, p float64) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	sorted := make([]time.Duration, len(samples))
	copy(sorted, samples)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	idx := int(float64(len(sorted)-1) * p)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func TestSQLiteWALConcurrentWriteAndLongRead(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "observer_server.db")
	writer, reader := openBenchDB(t, dbPath)
	linkIDs := seedBaselineTopology(t, writer)

	baseMs := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC).UnixMilli()
	var seq uint64 = 1

	// Seed 5,000 initial historical rows so the long-running read transaction scans nontrivial history.
	for b := 0; b < 50; b++ {
		if err := insertSampleBatch(writer, linkIDs, baseMs+int64(b*1000), seq, 100, 10, 1); err != nil {
			t.Fatalf("seed batch %d: %v", b, err)
		}
		seq += 10
	}

	// Coordinate deterministic overlap between long-running read snapshot and sustained writes (no long time.Sleep).
	readSnapshotOpen := make(chan struct{})
	halfWritesDone := make(chan struct{})
	allWritesDone := make(chan struct{})
	readErrCh := make(chan error, 1)
	var snapshotRowsCount int64

	go func() {
		tx, err := reader.Begin()
		if err != nil {
			readErrCh <- fmt.Errorf("begin long read: %w", err)
			return
		}
		defer func() { _ = tx.Rollback() }()

		// Establish WAL read snapshot immediately with initial query.
		if err := tx.QueryRow(`SELECT COUNT(*) FROM link_samples`).Scan(&snapshotRowsCount); err != nil {
			readErrCh <- fmt.Errorf("initial snapshot count: %w", err)
			return
		}
		close(readSnapshotOpen)

		<-halfWritesDone
		// Run heavy analytical aggregation inside the same long-lived read snapshot while writes continue.
		rows, err := tx.Query(`SELECT link_id, COUNT(*), AVG(rtt_ms), SUM(tx_bytes), SUM(rx_bytes) FROM link_samples GROUP BY link_id`)
		if err != nil {
			readErrCh <- fmt.Errorf("long analytical scan: %w", err)
			return
		}
		var groups int
		for rows.Next() {
			var lid, cnt, txB, rxB int64
			var avgRTT float64
			if scanErr := rows.Scan(&lid, &cnt, &avgRTT, &txB, &rxB); scanErr != nil {
				_ = rows.Close()
				readErrCh <- fmt.Errorf("scan group: %w", scanErr)
				return
			}
			groups++
		}
		if closeErr := rows.Close(); closeErr != nil {
			readErrCh <- closeErr
			return
		}

		<-allWritesDone
		var endSnapshotCount int64
		if err := tx.QueryRow(`SELECT COUNT(*) FROM link_samples`).Scan(&endSnapshotCount); err != nil {
			readErrCh <- fmt.Errorf("end snapshot count: %w", err)
			return
		}
		if endSnapshotCount != snapshotRowsCount || groups != 100 {
			readErrCh <- fmt.Errorf("snapshot isolation violated: start=%d end=%d groups=%d", snapshotRowsCount, endSnapshotCount, groups)
			return
		}
		readErrCh <- tx.Commit()
	}()

	<-readSnapshotOpen

	const totalBatches = 100
	const samplesPerBatch = 100
	const eventsPerBatch = 10
	latencies := make([]time.Duration, 0, totalBatches)
	start := time.Now()

	for b := 0; b < totalBatches; b++ {
		if b == totalBatches/2 {
			close(halfWritesDone)
		}
		t0 := time.Now()
		if err := insertSampleBatch(writer, linkIDs, baseMs+int64((50+b)*1000), seq, samplesPerBatch, eventsPerBatch, 1); err != nil {
			t.Fatalf("concurrent batch %d failed (possible SQLITE_BUSY): %v", b, err)
		}
		latencies = append(latencies, time.Since(t0))
		seq += eventsPerBatch
	}
	elapsed := time.Since(start)
	close(allWritesDone)

	if err := <-readErrCh; err != nil {
		t.Fatalf("concurrent long read failed: %v", err)
	}

	var finalCount int64
	if err := reader.QueryRow(`SELECT COUNT(*) FROM link_samples`).Scan(&finalCount); err != nil {
		t.Fatalf("final count query: %v", err)
	}
	wantFinal := int64(5000 + totalBatches*samplesPerBatch)
	if finalCount != wantFinal {
		t.Fatalf("final sample count=%d, want %d", finalCount, wantFinal)
	}

	totalRows := totalBatches * (samplesPerBatch + eventsPerBatch)
	rowsPerSec := float64(totalRows) / elapsed.Seconds()
	p95 := percentileDuration(latencies, 0.95)
	p50 := percentileDuration(latencies, 0.50)
	walBytes := fileSizeBytes(dbPath + "-wal")
	dbBytes := fileSizeBytes(dbPath)

	t.Logf("G08 Concurrent WAL Write+LongRead: batches=%d total_rows=%d elapsed=%v throughput=%.1f rows/s p50=%v p95=%v db_bytes=%d wal_bytes=%d snapshot_rows=%d",
		totalBatches, totalRows, elapsed.Round(time.Millisecond), rowsPerSec, p50, p95, dbBytes, walBytes, snapshotRowsCount)
}

func TestSQLiteWALOnlineBackupVACUUMInto(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "server_live.db")
	backupPath := filepath.Join(dir, "server_backup.db")

	writer, _ := openBenchDB(t, dbPath)
	linkIDs := seedBaselineTopology(t, writer)
	baseMs := time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC).UnixMilli()

	var seq atomic.Uint64
	seq.Store(1)
	for b := 0; b < 50; b++ {
		s := seq.Add(10) - 10
		if err := insertSampleBatch(writer, linkIDs, baseMs+int64(b*1000), s, 100, 10, 1); err != nil {
			t.Fatalf("seed batch %d: %v", b, err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	firstBatchCommitted := make(chan struct{})
	writerErrCh := make(chan error, 1)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		signaled := false
		idx := 50
		for {
			select {
			case <-ctx.Done():
				writerErrCh <- nil
				return
			default:
			}
			s := seq.Add(10) - 10
			if err := insertSampleBatch(writer, linkIDs, baseMs+int64(idx*1000), s, 50, 5, 1); err != nil {
				writerErrCh <- fmt.Errorf("concurrent backup write batch %d: %w", idx, err)
				return
			}
			idx++
			if !signaled {
				signaled = true
				close(firstBatchCommitted)
			}
		}
	}()

	<-firstBatchCommitted

	// Execute VACUUM INTO on a separate SQLite connection while writer goroutine commits concurrently.
	backupAdminDB, err := sql.Open("sqlite", sqliteDSN(dbPath))
	if err != nil {
		t.Fatalf("open backup admin conn: %v", err)
	}
	defer backupAdminDB.Close()

	vacuumStart := time.Now()
	if _, err := backupAdminDB.Exec(fmt.Sprintf(`VACUUM INTO '%s'`, filepath.ToSlash(backupPath))); err != nil {
		t.Fatalf("VACUUM INTO failed during concurrent writes: %v", err)
	}
	vacuumElapsed := time.Since(vacuumStart)

	cancel()
	wg.Wait()
	if wErr := <-writerErrCh; wErr != nil {
		t.Fatalf("background writer error: %v", wErr)
	}

	// Open the backup database independently and verify PRAGMA integrity_check == ok.
	verifyDB, err := sql.Open("sqlite", fmt.Sprintf("file:%s?mode=ro", filepath.ToSlash(backupPath)))
	if err != nil {
		t.Fatalf("open backup file: %v", err)
	}
	defer verifyDB.Close()

	var integrity string
	if err := verifyDB.QueryRow(`PRAGMA integrity_check;`).Scan(&integrity); err != nil {
		t.Fatalf("backup integrity_check query failed: %v", err)
	}
	if integrity != "ok" {
		t.Fatalf("backup integrity_check returned %q, want ok", integrity)
	}

	var nodeCnt, linkCnt, sampleCnt, eventCnt int64
	if err := verifyDB.QueryRow(`SELECT COUNT(*) FROM nodes`).Scan(&nodeCnt); err != nil {
		t.Fatalf("count backup nodes: %v", err)
	}
	if err := verifyDB.QueryRow(`SELECT COUNT(*) FROM links`).Scan(&linkCnt); err != nil {
		t.Fatalf("count backup links: %v", err)
	}
	if err := verifyDB.QueryRow(`SELECT COUNT(*) FROM link_samples`).Scan(&sampleCnt); err != nil {
		t.Fatalf("count backup link_samples: %v", err)
	}
	if err := verifyDB.QueryRow(`SELECT COUNT(*) FROM events`).Scan(&eventCnt); err != nil {
		t.Fatalf("count backup events: %v", err)
	}
	if nodeCnt != 50 || linkCnt != 100 || sampleCnt < 5000 || eventCnt < 500 {
		t.Fatalf("unexpected backup counts: nodes=%d links=%d samples=%d events=%d", nodeCnt, linkCnt, sampleCnt, eventCnt)
	}

	t.Logf("G08 Online Backup VACUUM INTO: elapsed=%v backup_bytes=%d nodes=%d links=%d samples=%d events=%d integrity=%s",
		vacuumElapsed.Round(time.Millisecond), fileSizeBytes(backupPath), nodeCnt, linkCnt, sampleCnt, eventCnt, integrity)
}

func TestSQLiteWALBatchedRetentionVacuumCheckpoint(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "retention.db")
	writer, reader := openBenchDB(t, dbPath)
	linkIDs := seedBaselineTopology(t, writer)

	cutoffMs := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC).UnixMilli()
	oldBaseMs := cutoffMs - (48 * time.Hour).Milliseconds()
	newBaseMs := cutoffMs + (24 * time.Hour).Milliseconds()

	var seq uint64 = 1
	// Insert 8,000 expired rows + 4,000 recent rows.
	for b := 0; b < 80; b++ {
		if err := insertSampleBatch(writer, linkIDs, oldBaseMs+int64(b*1000), seq, 100, 0, 1); err != nil {
			t.Fatalf("insert old batch %d: %v", b, err)
		}
	}
	for b := 0; b < 40; b++ {
		if err := insertSampleBatch(writer, linkIDs, newBaseMs+int64(b*1000), seq, 100, 0, 1); err != nil {
			t.Fatalf("insert recent batch %d: %v", b, err)
		}
	}

	walBefore := fileSizeBytes(dbPath + "-wal")
	dbBefore := fileSizeBytes(dbPath)

	// Run concurrent reads while retention deletes in 500-row transactions + incremental_vacuum(100) + PASSIVE checkpoint.
	stopReads := make(chan struct{})
	readErrCh := make(chan error, 1)
	go func() {
		for {
			select {
			case <-stopReads:
				readErrCh <- nil
				return
			default:
			}
			var cnt int64
			if err := reader.QueryRow(`SELECT COUNT(*) FROM link_samples WHERE observed_at_ms >= ?`, cutoffMs).Scan(&cnt); err != nil {
				readErrCh <- err
				return
			}
			if cnt != 4000 {
				readErrCh <- fmt.Errorf("recent rows mutated unexpectedly during retention: got %d", cnt)
				return
			}
		}
	}()

	totalDeleted := int64(0)
	batches := 0
	for {
		tx, err := writer.Begin()
		if err != nil {
			close(stopReads)
			t.Fatalf("begin retention batch: %v", err)
		}
		res, err := tx.Exec(
			`DELETE FROM link_samples WHERE id IN (SELECT id FROM link_samples WHERE observed_at_ms < ? LIMIT 500)`,
			cutoffMs,
		)
		if err != nil {
			_ = tx.Rollback()
			close(stopReads)
			t.Fatalf("delete retention batch: %v", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			_ = tx.Rollback()
			close(stopReads)
			t.Fatalf("rows affected: %v", err)
		}
		if err := tx.Commit(); err != nil {
			close(stopReads)
			t.Fatalf("commit retention batch: %v", err)
		}
		if affected == 0 {
			break
		}
		totalDeleted += affected
		batches++

		if _, err := writer.Exec(`PRAGMA incremental_vacuum(100);`); err != nil {
			close(stopReads)
			t.Fatalf("incremental_vacuum(100): %v", err)
		}
		var busy, logPages, checkpointed int
		if err := writer.QueryRow(`PRAGMA wal_checkpoint(PASSIVE);`).Scan(&busy, &logPages, &checkpointed); err != nil {
			close(stopReads)
			t.Fatalf("wal_checkpoint(PASSIVE): %v", err)
		}
	}

	close(stopReads)
	if rErr := <-readErrCh; rErr != nil {
		t.Fatalf("concurrent reader failed during retention: %v", rErr)
	}

	if totalDeleted != 8000 || batches != 16 {
		t.Fatalf("unexpected retention delete count: deleted=%d batches=%d", totalDeleted, batches)
	}

	var remaining int64
	if err := reader.QueryRow(`SELECT COUNT(*) FROM link_samples`).Scan(&remaining); err != nil {
		t.Fatalf("count remaining: %v", err)
	}
	if remaining != 4000 {
		t.Fatalf("expected 4000 remaining recent rows, got %d", remaining)
	}

	// Run one final PASSIVE checkpoint after reader goroutine ends so WAL frames can finish checkpointing.
	var busy, logPages, checkpointed int
	if err := writer.QueryRow(`PRAGMA wal_checkpoint(PASSIVE);`).Scan(&busy, &logPages, &checkpointed); err != nil {
		t.Fatalf("final wal_checkpoint(PASSIVE): %v", err)
	}
	walAfter := fileSizeBytes(dbPath + "-wal")
	dbAfter := fileSizeBytes(dbPath)

	t.Logf("G08 Batched Retention: deleted=%d batches=%d remaining=%d db_before=%d db_after=%d wal_before=%d wal_after=%d chkpt=(busy=%d,log=%d,moved=%d)",
		totalDeleted, batches, remaining, dbBefore, dbAfter, walBefore, walAfter, busy, logPages, checkpointed)
}

func TestSQLiteDiskBudgetGuard(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "budget.db")
	writer, reader := openBenchDB(t, dbPath)
	linkIDs := seedBaselineTopology(t, writer)

	const maxBudgetBytes int64 = 512 * 1024 // 512 KiB budget guard
	baseMs := time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC).UnixMilli()
	var seq uint64 = 1

	budgetDrops := 0
	for b := 0; b < 60; b++ {
		// Alternate low-priority (0) bulk samples with high-priority (2) critical samples.
		prio := 0
		if b%5 == 0 {
			prio = 2
		}
		if err := insertSampleBatch(writer, linkIDs, baseMs+int64(b*1000), seq, 100, 5, prio); err != nil {
			t.Fatalf("insert budget batch %d: %v", b, err)
		}
		seq += 5

		totalFootprint := fileSizeBytes(dbPath) + fileSizeBytes(dbPath+"-wal")
		if totalFootprint > maxBudgetBytes {
			// Enforce budget: drop oldest/low-priority samples in bounded transaction, reclaim pages, record audit gap.
			tx, err := writer.Begin()
			if err != nil {
				t.Fatalf("begin budget enforce tx: %v", err)
			}
			res, err := tx.Exec(`DELETE FROM link_samples WHERE id IN (SELECT id FROM link_samples ORDER BY priority ASC, observed_at_ms ASC LIMIT 800)`)
			if err != nil {
				_ = tx.Rollback()
				t.Fatalf("budget delete: %v", err)
			}
			dropped, _ := res.RowsAffected()
			if _, err := tx.Exec(
				`INSERT INTO audit_logs(created_at_ms, actor, action, detail) VALUES (?, 'storage_guard', 'telemetry.budget_drop', ?)`,
				baseMs+int64(b*1000),
				fmt.Sprintf(`{"dropped_rows":%d,"footprint_bytes":%d,"budget_bytes":%d}`, dropped, totalFootprint, maxBudgetBytes),
			); err != nil {
				_ = tx.Rollback()
				t.Fatalf("insert budget audit gap: %v", err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatalf("commit budget enforce: %v", err)
			}
			if _, err := writer.Exec(`PRAGMA incremental_vacuum(100);`); err != nil {
				t.Fatalf("budget incremental_vacuum: %v", err)
			}
			if _, err := writer.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`); err != nil {
				t.Fatalf("budget wal_checkpoint(TRUNCATE): %v", err)
			}
			budgetDrops++
		}
	}

	if budgetDrops == 0 {
		t.Fatalf("expected disk budget guard to trigger at least once under 512 KiB budget")
	}

	var auditGapCount int64
	if err := reader.QueryRow(`SELECT COUNT(*) FROM audit_logs WHERE action = 'telemetry.budget_drop'`).Scan(&auditGapCount); err != nil {
		t.Fatalf("query audit_logs: %v", err)
	}
	if auditGapCount != int64(budgetDrops) {
		t.Fatalf("audit gap count=%d, want %d", auditGapCount, budgetDrops)
	}

	var highPrioRemaining, lowPrioRemaining int64
	_ = reader.QueryRow(`SELECT COUNT(*) FROM link_samples WHERE priority = 2`).Scan(&highPrioRemaining)
	_ = reader.QueryRow(`SELECT COUNT(*) FROM link_samples WHERE priority = 0`).Scan(&lowPrioRemaining)
	if highPrioRemaining == 0 {
		t.Fatalf("expected high-priority samples to be preserved over low-priority samples")
	}

	finalFootprint := fileSizeBytes(dbPath) + fileSizeBytes(dbPath+"-wal")
	t.Logf("G08 Disk Budget Guard: drops=%d final_footprint=%d bytes (budget=%d) high_prio_kept=%d low_prio_kept=%d",
		budgetDrops, finalFootprint, maxBudgetBytes, highPrioRemaining, lowPrioRemaining)
}

func BenchmarkSQLiteWALBatchWrite(b *testing.B) {
	dbPath := filepath.Join(b.TempDir(), "bench.db")
	writer, _ := openBenchDB(b, dbPath)
	linkIDs := seedBaselineTopology(b, writer)
	baseMs := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC).UnixMilli()

	const samplesPerBatch = 100
	const eventsPerBatch = 10
	latencies := make([]time.Duration, 0, b.N)

	b.ResetTimer()
	startAll := time.Now()
	for i := 0; i < b.N; i++ {
		t0 := time.Now()
		seq := uint64(i*eventsPerBatch + 1)
		if err := insertSampleBatch(writer, linkIDs, baseMs+int64(i*1000), seq, samplesPerBatch, eventsPerBatch, 1); err != nil {
			b.Fatalf("bench batch %d: %v", i, err)
		}
		latencies = append(latencies, time.Since(t0))
	}
	totalElapsed := time.Since(startAll)
	b.StopTimer()

	totalRows := float64(b.N * (samplesPerBatch + eventsPerBatch))
	if totalElapsed > 0 {
		b.ReportMetric(totalRows/totalElapsed.Seconds(), "rows/s")
	}
	p95 := percentileDuration(latencies, 0.95)
	b.ReportMetric(float64(p95.Microseconds())/1000.0, "p95_ms")
}
