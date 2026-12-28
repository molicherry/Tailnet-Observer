package lite

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	_ "modernc.org/sqlite"
)

// Keep each private heartbeat and its optional Full selection changes
// together as one immutable retry unit (ADR-0010, ADR-0021).
type outbox struct {
	db       *sql.DB
	ns       protocol.NamespaceBinding
	agent    string
	maxBytes int64
	maxPages int64

	// Committed counters are scoped to this open target. They never enter
	// pending payloads, so an old queue cannot report another session's totals.
	discarded      atomic.Uint64
	sampleFailures atomic.Uint64
}

var (
	errOutbox = errors.New("cannot read or persist the private Lite queue")
	errTarget = errors.New("Lite queue belongs to a different target or application")
)

// The host supplies a private directory and holds its single-process lock.
// Never pass a raw path as a SQLite DSN or put a credential in the database.
func openOutbox(ctx context.Context, path string, ns protocol.NamespaceBinding, agent, addr string) (*outbox, error) {
	db, err := openLocalDB(ctx, path, 3*time.Second)
	if err != nil {
		return nil, err
	}
	return prepareOutbox(ctx, db, ns, agent, addr)
}

func openLocalDB(ctx context.Context, path string, busyLimit time.Duration) (*sql.DB, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errOutbox
	}
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return nil, errOutbox
	} else if err != nil && !os.IsNotExist(err) {
		return nil, errOutbox
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil || f.Close() != nil {
		return nil, errOutbox
	}
	uri := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	if !strings.HasPrefix(uri.Path, "/") {
		uri.Path = "/" + uri.Path
	}
	uri.RawQuery = "_pragma=busy_timeout(" + strconv.FormatInt(busyLimit.Milliseconds(), 10) + ")&_pragma=synchronous(FULL)&_txlock=immediate"
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, errOutbox
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func prepareOutbox(ctx context.Context, db *sql.DB, ns protocol.NamespaceBinding, agent, addr string) (*outbox, error) {
	q := &outbox{db: db, ns: ns, agent: agent, maxBytes: protocol.DefaultDiskSpoolBytes}
	target := sha256.Sum256([]byte(ns.Key() + "\x00" + agent + "\x00" + addr))
	if err := q.initialize(ctx, target[:]); err != nil {
		return nil, errors.Join(err, q.close())
	}
	// All v1 outboxes use FULL auto-vacuum. A free page is reclaimable at
	// commit only in that mode. Never rewrite an unknown store to enable it.
	var pageSize, vacuum int64
	if db.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize) != nil ||
		db.QueryRowContext(ctx, "PRAGMA auto_vacuum").Scan(&vacuum) != nil ||
		pageSize <= 0 || pageSize > protocol.DefaultDiskSpoolBytes || vacuum != 1 {
		return nil, errors.Join(errOutbox, q.close())
	}
	q.maxPages = protocol.DefaultDiskSpoolBytes / pageSize
	return q, nil
}

func (q *outbox) close() error {
	if q.db.Close() != nil {
		return errOutbox
	}
	return nil
}

func (q *outbox) initialize(ctx context.Context, target []byte) error {
	var version, app, objects int
	if q.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version) != nil ||
		q.db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&app) != nil {
		return errOutbox
	}
	if version == 0 && app == 0 {
		if q.db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&objects) != nil || objects != 0 {
			return errTarget
		}
		// Reclaim freed pages when a long offline backlog drains.
		if _, err := q.db.ExecContext(ctx, "PRAGMA auto_vacuum=FULL"); err != nil {
			return errOutbox
		}
		return q.write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `
				CREATE TABLE binding (id INTEGER PRIMARY KEY CHECK(id=1), target BLOB NOT NULL,
					last_sample INTEGER NOT NULL DEFAULT 0, gap INTEGER NOT NULL DEFAULT 0);
				CREATE TABLE pending (id INTEGER PRIMARY KEY AUTOINCREMENT, captured INTEGER NOT NULL, payload BLOB NOT NULL);
				PRAGMA application_id=0x544F4C51;
				PRAGMA user_version=1;`); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "INSERT INTO binding(id,target) VALUES(1,?)", target)
			return err
		})
	}
	var stored []byte
	if version != 1 || app != 0x544F4C51 ||
		q.db.QueryRowContext(ctx, "SELECT target FROM binding WHERE id=1").Scan(&stored) != nil ||
		!bytes.Equal(stored, target) {
		return errTarget
	}
	return nil
}

// All SQL errors are collapsed here. Paths, bound values and database
// messages must not be carried into service logs.
func (q *outbox) write(ctx context.Context, apply func(*sql.Tx) error) error {
	return localWrite(ctx, q.db, apply)
}

func localWrite(ctx context.Context, db *sql.DB, apply func(*sql.Tx) error) (err error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return errOutbox
	}
	defer func() {
		if e := tx.Rollback(); e != nil && !errors.Is(e, sql.ErrTxDone) {
			err = errOutbox
		}
	}()
	if apply(tx) != nil || tx.Commit() != nil {
		return errOutbox
	}
	return nil
}

// Reserve space for the SDK's per-attempt sent_at and clock exchange. An
// unsendable sample must not permanently block the oldest-first queue.
func encodePending(b *protocol.TelemetryBatch) ([]byte, error) {
	b.PayloadSHA256 = ""
	raw, err := protocol.EncodeBatchJSON(b)
	if err != nil {
		return nil, err
	}
	const reserve = 512
	if len(raw)+reserve > protocol.MaxUncompressedBatchBytes {
		return nil, protocol.ErrPayloadTooLarge
	}
	if len(raw) >= protocol.MaxCompressedBatchBytes-4096 {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		if _, err := gz.Write(raw); errors.Join(err, gz.Close()) != nil {
			return nil, errOutbox
		}
		if buf.Len()+reserve > protocol.MaxCompressedBatchBytes {
			return nil, protocol.ErrPayloadTooLarge
		}
	}
	return raw, nil
}

// Record an observation and any loss atomically. A nil batch marks a
// collector gap and never masquerades as a VPN state or an empty snapshot.
func (q *outbox) record(ctx context.Context, now time.Time, b *protocol.TelemetryBatch) (bool, error) {
	var gap bool
	var discarded uint64
	err := q.write(ctx, func(tx *sql.Tx) error {
		removed, err := tx.ExecContext(ctx, "DELETE FROM pending WHERE captured<=?", now.Add(-protocol.DefaultDiskSpoolRetention).UnixNano())
		if err != nil {
			return err
		}
		n, err := removed.RowsAffected()
		if err != nil {
			return err
		}
		discarded = uint64(n)
		var last, used int64
		if err := tx.QueryRowContext(ctx, `SELECT last_sample,gap,(SELECT coalesce(sum(length(payload)),0) FROM pending)
			FROM binding WHERE id=1`).Scan(&last, &gap, &used); err != nil {
			return err
		}
		gap = gap || n > 0 || b == nil || (last != 0 && now.Sub(time.Unix(0, last)) >= 2*sampleInterval)
		if b != nil {
			d := b.Node.LatestDiagnostic
			if d == nil {
				return errOutbox
			}
			d.OfflineCacheStatus = protocol.OfflineCacheEmpty
			if used > 0 {
				d.OfflineCacheStatus = protocol.OfflineCacheBuffering
			}
			if !q.matches(b) || !d.CapturedAt.Equal(now) {
				return errOutbox
			}
			data, err := encodePending(b)
			if err == nil && (gap || used+int64(len(data)) > q.maxBytes) {
				gap = true
				d.OfflineCacheStatus = protocol.OfflineCacheDegradedDropped
				data, err = encodePending(b)
			}
			if err != nil && !errors.Is(err, protocol.ErrPayloadTooLarge) {
				return err
			}
			if err == nil && int64(len(data)) <= q.maxBytes {
				remaining := q.maxBytes - int64(len(data))
				if used > remaining {
					evicted, err := tx.ExecContext(ctx, `DELETE FROM pending WHERE id IN (
						SELECT id FROM (SELECT id,sum(length(payload)) OVER (ORDER BY id DESC) AS size FROM pending)
						WHERE size>?)`, remaining)
					if err != nil {
						return err
					}
					n, err := evicted.RowsAffected()
					if err != nil || n < 1 {
						return errOutbox
					}
					discarded += uint64(n)
				}
				row, err := tx.ExecContext(ctx, "INSERT INTO pending(captured,payload) VALUES(?,?)", now.UnixNano(), data)
				if err != nil {
					return err
				}
				id, err := row.LastInsertId()
				if err != nil {
					return err
				}
				if err := q.fitPages(ctx, tx, id, b, &gap, &discarded); err != nil {
					return err
				}
				_, err = tx.ExecContext(ctx, "UPDATE binding SET last_sample=?,gap=0 WHERE id=1", now.UnixNano())
				return err
			}
			// The valid batch itself cannot fit the per-batch or byte limit.
			discarded++
			gap = true
		}
		_, err = tx.ExecContext(ctx, "UPDATE binding SET gap=1 WHERE id=1")
		return err
	})
	if err == nil {
		q.discarded.Add(discarded)
	}
	return gap, err
}

// fitPages includes SQLite metadata and internal fragmentation in the
// committed file limit (ADR-0025). The serialized payload limit alone
// cannot bound those pages. A rollback leaves the previous queue intact.
func (q *outbox) fitPages(ctx context.Context, tx *sql.Tx, latest int64, b *protocol.TelemetryBatch, gap *bool, discarded *uint64) error {
	for {
		var used int64
		if err := tx.QueryRowContext(ctx, "SELECT page_count-freelist_count FROM pragma_page_count(), pragma_freelist_count()").Scan(&used); err != nil {
			return err
		}
		if used <= q.maxPages {
			return nil
		}
		if !*gap {
			// The marker changes both length and digest. Recompute the
			// footprint after updating the new row, never an in-flight one.
			*gap = true
			b.Node.LatestDiagnostic.OfflineCacheStatus = protocol.OfflineCacheDegradedDropped
			marked, err := encodePending(b)
			if err != nil || int64(len(marked)) > q.maxBytes {
				return errOutbox
			}
			if _, err := tx.ExecContext(ctx, "UPDATE pending SET payload=? WHERE id=?", marked, latest); err != nil {
				return err
			}
			continue
		}
		r, err := tx.ExecContext(ctx, "DELETE FROM pending WHERE id=(SELECT min(id) FROM pending) AND id<?", latest)
		if err != nil {
			return err
		}
		if n, err := r.RowsAffected(); err != nil || n != 1 {
			return errOutbox
		}
		(*discarded)++
	}
}

func (q *outbox) matches(b *protocol.TelemetryBatch) bool {
	return b.Node.LatestDiagnostic != nil && b.TargetNamespaceKey == q.ns.Key() &&
		b.IdempotencyKey.AgentID == q.agent && b.IdempotencyKey.InstanceID == q.ns.InstanceID &&
		b.Node.Binding.NodeID == q.ns.LocalNodeID && b.Node.Binding.TailnetID == q.ns.TailnetID &&
		b.SentAt.IsZero() && b.ClockExchange == nil && ingest.ValidBatchForChannel(b, q.ns.Channel)
}

func (q *outbox) first(ctx context.Context, now time.Time) (int64, *protocol.TelemetryBatch, error) {
	id, b, _, err := q.firstForReport(ctx, now)
	return id, b, err
}

// Count the remaining rows in the same read snapshot as the queue head.
// Only the scheduler owns delivery and sampling for this process.
func (q *outbox) firstForReport(ctx context.Context, now time.Time) (int64, *protocol.TelemetryBatch, *protocol.QueueHealth, error) {
	var id, captured, pending int64
	var data []byte
	err := q.db.QueryRowContext(ctx, `SELECT id,captured,(SELECT count(*) FROM pending)-1,CASE WHEN length(payload)<=? THEN payload END
		FROM pending ORDER BY id LIMIT 1`, protocol.MaxUncompressedBatchBytes).Scan(&id, &captured, &pending, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, nil, nil
	}
	if err != nil {
		return 0, nil, nil, errOutbox
	}
	if captured <= now.Add(-protocol.DefaultDiskSpoolRetention).UnixNano() {
		if _, err := q.record(ctx, now, nil); err != nil {
			return 0, nil, nil, err
		}
		return q.firstForReport(ctx, now)
	}
	b, err := protocol.DecodeBatchJSON(bytes.NewReader(data))
	if err != nil || !q.matches(b) || b.Node.LatestDiagnostic.CapturedAt.UnixNano() != captured {
		return 0, nil, nil, errOutbox
	}
	digest, err := b.ComputeContentDigest()
	if err != nil || digest != b.PayloadSHA256 {
		return 0, nil, nil, errOutbox
	}
	discarded, failed := q.discarded.Load(), q.sampleFailures.Load()
	if pending < 0 || pending > math.MaxUint32 || discarded > math.MaxUint32 || failed > math.MaxUint32 {
		return id, b, nil, nil
	}
	return id, b, &protocol.QueueHealth{Pending: uint32(pending), Discarded: uint32(discarded), SampleFailures: uint32(failed)}, nil
}

// Never remove by position. Retention can evict the in-flight row during
// the network request, and an ACK for it cannot acknowledge its successor.
func (q *outbox) acknowledge(ctx context.Context, id int64) error {
	if _, err := q.db.ExecContext(ctx, "DELETE FROM pending WHERE id=?", id); err != nil {
		return errOutbox
	}
	return nil
}
