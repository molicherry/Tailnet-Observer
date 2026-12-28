package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const (
	mebibyte             = 1 << 20
	storageCheckInterval = 10 * time.Second
)

// DiskLimits applies to the monitoring database only. Zero keeps the original
// SQLite defaults. The WAL threshold is a sampled admission policy, not a
// byte-perfect cap on concurrent writers, checkpoints or maintenance.
type DiskLimits struct {
	DatabaseMiB int64
	WALMiB      int64
}

func (b DiskLimits) Valid() bool {
	return (b.DatabaseMiB == 0 || b.DatabaseMiB >= 64 && b.DatabaseMiB <= 1<<20) &&
		(b.WALMiB == 0 || b.WALMiB >= 8 && b.WALMiB <= 4096)
}

// DiskHealth contains no filenames, SQL, credentials or user data. Measured
// times are Unix seconds. Byte counts have no meaning until MeasuredAt is set.
type DiskHealth struct {
	MeasuredAt       int64 `json:"measured_at"`
	AttemptFailed    bool  `json:"attempt_failed"`
	LastFullAt       int64 `json:"last_full_at"`
	Paused           bool  `json:"paused"`
	DatabaseBytes    int64 `json:"database_bytes"`
	ReusableBytes    int64 `json:"reusable_bytes"`
	MainFileBytes    int64 `json:"main_file_bytes"`
	WALFileBytes     int64 `json:"wal_file_bytes"`
	WALPendingBytes  int64 `json:"wal_pending_bytes"`
	DatabaseLimitMiB int64 `json:"database_limit_mib"`
	WALThresholdMiB  int64 `json:"wal_threshold_mib"`
}

type diskMonitor struct {
	path     string
	limits   DiskLimits
	sample   atomic.Pointer[DiskHealth]
	lastFull atomic.Int64
}

var ErrWALPressure = errors.New("monitoring database WAL backlog")

// Attach both per-connection pragmas to the writer's DSN. Setting them on a
// single sql.Conn would lose the limits when database/sql replaces it.
func (b DiskLimits) writerOptions(ctx context.Context, uri string) (string, error) {
	var options string
	if b.DatabaseMiB != 0 {
		db, err := sql.Open("sqlite", uri+"&mode=rw")
		if err != nil {
			return "", err
		}
		var size, pages int64
		err = db.QueryRowContext(ctx, "SELECT page_size,page_count FROM pragma_page_size(),pragma_page_count()").Scan(&size, &pages)
		if err = errors.Join(err, db.Close()); err != nil {
			return "", err
		}
		if size < 512 || size > 65536 || size&(size-1) != 0 || pages < 0 {
			return "", ErrInvalid
		}
		limit := b.DatabaseMiB * mebibyte / size
		if pages > limit {
			return "", errors.New("database exceeds configured page limit")
		}
		options = fmt.Sprintf("&_pragma=max_page_count(%d)", limit)
	}
	if b.WALMiB != 0 {
		options += fmt.Sprintf("&_pragma=journal_size_limit(%d)", b.WALMiB*mebibyte)
	}
	return options, nil
}

func (b DiskLimits) verify(ctx context.Context, db *sql.DB) error {
	if b.DatabaseMiB != 0 {
		var limit, size int64
		if err := db.QueryRowContext(ctx, "PRAGMA max_page_count").Scan(&limit); err != nil {
			return err
		}
		if err := db.QueryRowContext(ctx, "PRAGMA page_size").Scan(&size); err != nil {
			return err
		}
		if limit*size != b.DatabaseMiB*mebibyte {
			return errors.New("SQLite page limit not applied")
		}
	}
	if b.WALMiB != 0 {
		var limit int64
		if err := db.QueryRowContext(ctx, "PRAGMA journal_size_limit").Scan(&limit); err != nil {
			return err
		}
		if limit != b.WALMiB*mebibyte {
			return errors.New("SQLite WAL retention limit not applied")
		}
	}
	return nil
}

func (s *Store) DiskHealth() DiskHealth {
	var h DiskHealth
	if snapshot := s.disk.sample.Load(); snapshot != nil {
		h = *snapshot
	}
	h.DatabaseLimitMiB = s.disk.limits.DatabaseMiB
	h.WALThresholdMiB = s.disk.limits.WALMiB
	h.LastFullAt = s.disk.lastFull.Load()
	return h
}

func (s *Store) recordIngestError(err error) {
	var failure *sqlite.Error
	if errors.As(err, &failure) && failure.Code()&255 == sqlite3.SQLITE_FULL {
		s.disk.lastFull.Store(time.Now().Unix())
	}
}

func (s *Store) watchDisk(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		step, cancel := context.WithTimeout(ctx, 3*time.Second)
		s.sampleDisk(step)
		cancel()
		timer.Reset(storageCheckInterval)
	}
}

// Only the storage worker calls sampleDisk. Neither a Web request nor a
// telemetry transaction performs a checkpoint or waits on a history reader.
func (s *Store) sampleDisk(ctx context.Context) {
	h, err := s.disk.measure(ctx)
	if err != nil {
		h = s.DiskHealth()
		h.AttemptFailed = true
	} else {
		h.MeasuredAt = time.Now().Unix()
		threshold := s.disk.limits.WALMiB
		h.Paused = threshold > 0 && h.WALPendingBytes >= threshold*mebibyte
	}
	s.disk.sample.Store(&h)
}

func fileLength(path string, optional bool) (int64, error) {
	st, err := os.Lstat(path)
	if optional && errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !st.Mode().IsRegular() || st.Size() < 0 {
		return 0, ErrInvalid
	}
	return st.Size(), nil
}

func (m *diskMonitor) measure(ctx context.Context) (h DiskHealth, err error) {
	path, err := filepath.Abs(m.path)
	if err != nil {
		return h, err
	}
	uri := sqliteFile(path)
	uri.RawQuery = "mode=rw&_pragma=busy_timeout(0)&_pragma=synchronous(FULL)"
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return h, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	db.SetMaxOpenConns(1)
	var size, pages, free, app, version int64
	if err := db.QueryRowContext(ctx, `SELECT page_size,page_count,freelist_count,application_id,user_version
       FROM pragma_page_size(),pragma_page_count(),pragma_freelist_count(),pragma_application_id(),pragma_user_version()`).
		Scan(&size, &pages, &free, &app, &version); err != nil {
		return h, err
	}
	if size < 512 || size > 65536 || size&(size-1) != 0 || pages < 1 || free < 0 || free > pages || app != 0x544f5356 || version != serverSchema {
		return h, ErrInvalid
	}
	h.DatabaseBytes = pages * size
	h.ReusableBytes = free * size
	var busy, frames, moved int64
	if err := db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &frames, &moved); err != nil {
		return h, err
	}
	if busy != 0 || frames < 0 || moved < 0 || moved > frames {
		return h, errors.New("WAL checkpoint unavailable")
	}
	h.WALPendingBytes = (frames - moved) * size
	if ctx.Err() != nil {
		return h, ctx.Err()
	}
	h.MainFileBytes, err = fileLength(path, false)
	if err != nil {
		return h, err
	}
	h.WALFileBytes, err = fileLength(path+"-wal", true)
	return h, err
}
