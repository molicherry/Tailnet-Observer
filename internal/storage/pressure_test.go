package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func limitedFrames(t *testing.T, limits DiskLimits) *Store {
	t.Helper()
	s, err := OpenWithLimits(t.Context(), filepath.Join(t.TempDir(), "private.sqlite"), limits)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := s.Register(t.Context(), "agent", testNS.InstanceID, frameBatch(time.Now(), 1).Node.Binding); err != nil {
		t.Fatal(err)
	}
	return s
}

func measured(t *testing.T, s *Store) DiskHealth {
	t.Helper()
	s.sampleDisk(t.Context())
	h := s.DiskHealth()
	if h.AttemptFailed || h.MeasuredAt == 0 || h.MainFileBytes <= 0 || h.DatabaseBytes <= 0 || h.ReusableBytes > h.DatabaseBytes {
		_, why := s.disk.measure(t.Context())
		t.Fatal("storage snapshot unavailable", h, why)
	}
	return h
}

func TestDiskHealthFileSizeAndWALBacklog(t *testing.T) {
	s := limitedFrames(t, DiskLimits{DatabaseMiB: 64, WALMiB: 8})
	ctx := t.Context()
	if h := s.DiskHealth(); h.MeasuredAt != 0 || h.AttemptFailed || h.Paused || h.DatabaseLimitMiB != 64 || h.WALThresholdMiB != 8 {
		t.Fatal(h)
	}
	start := time.Now().UTC().Add(-time.Minute)
	b := frameBatch(start, 1)
	saveFrame(t, s, b)
	if _, err := s.db.ExecContext(ctx, "CREATE TABLE lab_load(pressure BLOB)"); err != nil {
		t.Fatal(err)
	}
	if h := measured(t, s); h.Paused || h.WALPendingBytes != 0 {
		t.Fatal(h)
	}
	r, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := r.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			t.Error(err)
		}
	}()
	var count int
	if err := r.QueryRowContext(ctx, "SELECT COUNT(*) FROM lab_load").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	if _, err := s.db.ExecContext(ctx, "INSERT INTO lab_load VALUES(zeroblob(9*1024*1024))"); err != nil {
		t.Fatal(err)
	}
	h := measured(t, s)
	if !h.Paused || h.WALPendingBytes < 8<<20 || h.WALFileBytes < h.WALPendingBytes {
		t.Fatal(h)
	}
	t.Logf("pinned snapshot: WAL=%d pending=%d", h.WALFileBytes, h.WALPendingBytes)
	// A canceled measurement must never look like a successful checkpoint.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	s.sampleDisk(canceled)
	failed := s.DiskHealth()
	if !failed.AttemptFailed || !failed.Paused || failed.MeasuredAt != h.MeasuredAt || failed.WALPendingBytes != h.WALPendingBytes {
		t.Fatal(failed)
	}
	second := frameBatch(start, 2)
	if ack, err := s.Ingest(ctx, second); !errors.Is(err, ErrWALPressure) || ack.AckedThroughSeq != 0 {
		t.Fatal("false ACK or uncaught pressure", ack, err)
	}
	if ack, err := s.Ingest(ctx, b); err != nil || ack.AckedThroughSeq != 1 {
		t.Fatal("duplicate lost", ack, err)
	}
	conflict := frameBatch(start, 1)
	conflict.Node.Hostname = "change"
	if _, err := s.Ingest(ctx, conflict); !errors.Is(err, ErrConflict) {
		t.Fatal("conflict hidden", err)
	}
	requireCounts(t, s, 1, 0)
	if err := r.QueryRowContext(ctx, "SELECT COUNT(*) FROM lab_load").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	if err := r.Rollback(); err != nil {
		t.Fatal(err)
	}
	h = measured(t, s)
	if h.Paused || h.WALPendingBytes != 0 {
		t.Fatal(h)
	}
	t.Logf("released snapshot: WAL=%d pending=%d", h.WALFileBytes, h.WALPendingBytes)
	if ack, err := s.Ingest(ctx, second); err != nil || ack.AckedThroughSeq != 2 {
		t.Fatal(ack, err)
	}
	if _, err := s.db.ExecContext(ctx, "DELETE FROM lab_load"); err != nil {
		t.Fatal(err)
	}
	h = measured(t, s)
	if h.ReusableBytes == 0 || h.Paused {
		t.Fatal(h)
	}
	requireCounts(t, s, 2, 0)
	body, err := json.Marshal(h)
	if err != nil || strings.Contains(string(body), "private.sqlite") || strings.Contains(string(body), "test-tailnet") || strings.Contains(string(body), "lab_load") {
		t.Fatal("unsafe fields or encoding", err)
	}
}

func TestDiskFullDoesNotAcknowledgeAndCanRetry(t *testing.T) {
	s := limitedFrames(t, DiskLimits{})
	ctx := t.Context()
	start := time.Now().UTC().Add(-time.Minute)
	b := frameBatch(start, 1)
	saveFrame(t, s, b)
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE lab_load(pressure BLOB);
    CREATE TEMP TRIGGER require_pages AFTER INSERT ON batches BEGIN
    INSERT INTO lab_load VALUES(zeroblob(1048576)); END;`); err != nil {
		t.Fatal(err)
	}
	var pages, limit int64
	if err := s.db.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pages); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRowContext(ctx, fmt.Sprintf("PRAGMA max_page_count=%d", pages)).Scan(&limit); err != nil || limit != pages {
		t.Fatal(limit, err)
	}
	second := frameBatch(start, 2)
	if ack, err := s.Ingest(ctx, second); err == nil || ack.AckedThroughSeq != 0 || s.DiskHealth().LastFullAt == 0 {
		t.Fatal("full batch not rejected", ack, err)
	}
	requireCounts(t, s, 1, 0)
	frameCounts(t, s, 1, 1)
	if ack, err := s.Ingest(ctx, b); err != nil || ack.AckedThroughSeq != 1 {
		t.Fatal(ack, err)
	}
	if err := s.db.QueryRowContext(ctx, "PRAGMA max_page_count=16384").Scan(&limit); err != nil || limit != 16384 {
		t.Fatal(limit, err)
	}
	if ack, err := s.Ingest(ctx, second); err != nil || ack.AckedThroughSeq != 2 {
		t.Fatal(ack, err)
	}
	requireCounts(t, s, 2, 0)
	frameCounts(t, s, 2, 1)
	if h := measured(t, s); h.LastFullAt == 0 || h.Paused {
		t.Fatal(h)
	}
}

func TestDiskWriterLimitsSurviveConnectionChange(t *testing.T) {
	for _, limits := range []DiskLimits{{}, {64, 8}, {1048576, 4096}, {0, 24}, {768, 0}} {
		s := limitedFrames(t, limits)
		s.db.SetMaxIdleConns(0)
		if err := limits.verify(t.Context(), s.db); err != nil {
			t.Fatal(limits, err)
		}
		if h := measured(t, s); h.Paused {
			t.Fatal(h)
		}
	}
	for _, limits := range []DiskLimits{{-1, 0}, {1, 0}, {63, 0}, {1048577, 8}, {0, 7}, {0, -1}, {64, 4097}} {
		file := filepath.Join(t.TempDir(), "limit")
		if _, err := OpenWithLimits(t.Context(), file, limits); !errors.Is(err, ErrInvalid) {
			t.Fatal(limits, err)
		}
		if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("invalid limit created file")
		}
	}
}

func TestDiskConcurrentSnapshotAndIngest(t *testing.T) {
	s := limitedFrames(t, DiskLimits{})
	ctx := t.Context()
	start := time.Now().UTC().Add(-time.Hour)
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 10 {
			s.sampleDisk(ctx)
		}
	})
	wg.Go(func() {
		for range 1000 {
			h := s.DiskHealth()
			if h.Paused || h.ReusableBytes > h.DatabaseBytes {
				t.Error(h)
				return
			}
		}
	})
	for i := 1; i <= 16; i++ {
		saveFrame(t, s, frameBatch(start, i))
	}
	wg.Wait()
	if h := measured(t, s); h.Paused {
		t.Fatal(h)
	}
	requireCounts(t, s, 16, 0)
}
