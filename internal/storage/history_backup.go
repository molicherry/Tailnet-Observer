package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"modernc.org/sqlite"
)

// HistoryOwner is supplied by the local receiver profile, never a request.
// The caller protects the profile and both directories for the whole call.
type HistoryOwner struct {
	Namespace                   protocol.NamespaceBinding
	AgentID, ReaderNodeID, Mode string
}

// HistoryManifest is private metadata for an isolated, self-contained copy.
// It detects corruption and accidental cross-profile use, not a malicious owner.
type HistoryManifest struct {
	Format  int    `json:"format"`
	Schema  int    `json:"schema"`
	Profile string `json:"profile"`
	Bytes   int64  `json:"bytes"`
	SHA256  string `json:"sha256"`
}

func (o HistoryOwner) profile() string {
	if o.Namespace.Validate() != nil || !ingest.ValidID(o.AgentID) || !ingest.ValidID(o.ReaderNodeID) ||
		(o.Mode != "host" && o.Mode != "standalone") {
		return ""
	}
	sum := sha256.Sum256([]byte("observer/history/v1\x00" + o.Mode + "\x00" + o.Namespace.Key() + "\x00" + o.AgentID + "\x00" + o.ReaderNodeID))
	return hex.EncodeToString(sum[:])
}

func (o HistoryOwner) check(ctx context.Context, tx *sql.Tx) error {
	var app, version int
	if err := tx.QueryRowContext(ctx, "PRAGMA application_id").Scan(&app); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if app != 0x544f5356 || version != serverSchema {
		return ErrInvalid
	}
	if err := verifyServerSchema(ctx, tx, version); err != nil {
		return err
	}
	return verifyBinding(ctx, tx, o.AgentID, o.Namespace.InstanceID, protocol.TailnetBinding{
		ControlURL: "https://controlplane.tailscale.com", TailnetID: o.Namespace.TailnetID, NodeID: o.Namespace.LocalNodeID,
	})
}

// Pin a read transaction across all page steps. Concurrent WAL commits must
// neither extend the snapshot nor cause the driver to restart it indefinitely.
func (o HistoryOwner) read(ctx context.Context, path string, immutable bool, visit func(*sql.Conn, *sql.Tx) error) (err error) {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !filepath.IsAbs(path) || o.profile() == "" {
		return ErrInvalid
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return ErrInvalid
	}
	uri := sqliteFile(path)
	uri.RawQuery = "mode=ro&_pragma=query_only(1)&_pragma=trusted_schema(0)&_pragma=busy_timeout(500)"
	if immutable {
		uri.RawQuery += "&immutable=1"
	}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	c, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, c.Close()) }()
	tx, err := c.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() {
		if e := tx.Rollback(); e != nil && !errors.Is(e, sql.ErrTxDone) {
			err = errors.Join(err, e)
		}
	}()
	if err := o.check(ctx, tx); err != nil {
		return err
	}
	if err := visit(c, tx); err != nil {
		return err
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, current) {
		return ErrInvalid
	}
	return ctx.Err()
}

func copyPages(ctx context.Context, c *sql.Conn, dest string) error {
	uri := sqliteFile(dest)
	uri.RawQuery = "mode=rw&_pragma=synchronous(FULL)"
	return c.Raw(func(driver any) (err error) {
		src, ok := driver.(interface {
			NewBackup(string) (*sqlite.Backup, error)
		})
		if !ok {
			return errors.New("SQLite online backup unavailable")
		}
		b, err := src.NewBackup(uri.String())
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, b.Finish()) }()
		for ctx.Err() == nil {
			more, err := b.Step(128)
			if err != nil || !more {
				return err
			}
		}
		return ctx.Err()
	})
}

func noJournals(path string) bool {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}

// The caller must supply a new path in a dedicated private directory. On
// failure remove only the inode this call created, never a replacement.
func newHistoryFile(ctx context.Context, dest string, write func(*os.File) error) (err error) {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !filepath.IsAbs(dest) || !noJournals(dest) {
		return ErrInvalid
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		return errors.Join(err, f.Close())
	}
	defer func() {
		err = errors.Join(err, f.Close())
		current, statErr := os.Lstat(dest)
		if statErr != nil || !os.SameFile(info, current) {
			err = errors.Join(err, ErrConflict)
			return
		}
		if err != nil {
			err = errors.Join(err, os.Remove(dest))
		}
	}()
	if err := write(f); err != nil {
		return err
	}
	if !noJournals(dest) {
		return ErrInvalid
	}
	if err := f.Sync(); err != nil {
		return err
	}
	return ctx.Err()
}

type historyReader struct {
	ctx context.Context
	r   io.Reader
}

func (r historyReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func (o HistoryOwner) manifest(ctx context.Context, path string) (m HistoryManifest, err error) {
	if ctx.Err() != nil {
		return m, ctx.Err()
	}
	if !filepath.IsAbs(path) || !noJournals(path) || o.profile() == "" {
		return m, ErrInvalid
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return m, ErrInvalid
	}
	f, err := os.Open(path)
	if err != nil {
		return m, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	hash := sha256.New()
	n, err := io.Copy(hash, historyReader{ctx, f})
	if err != nil {
		return m, err
	}
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) || current.Size() != n || n != info.Size() || !current.ModTime().Equal(info.ModTime()) {
		return m, ErrInvalid
	}
	return HistoryManifest{1, serverSchema, o.profile(), n, hex.EncodeToString(hash.Sum(nil))}, nil
}

func (o HistoryOwner) integrity(ctx context.Context, path string) error {
	return o.read(ctx, path, true, func(_ *sql.Conn, tx *sql.Tx) error {
		var result string
		if err := tx.QueryRowContext(ctx, "PRAGMA integrity_check(1)").Scan(&result); err != nil {
			return err
		}
		var broken bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_foreign_key_check)").Scan(&broken); err != nil {
			return err
		}
		if result != "ok" || broken || !noJournals(path) {
			return ErrInvalid
		}
		return nil
	})
}

// Backup produces one history image. It excludes credentials and the other
// service databases. Only return a manifest after checking the output.
func (o HistoryOwner) Backup(ctx context.Context, source, dest string) (HistoryManifest, error) {
	var m HistoryManifest
	err := newHistoryFile(ctx, dest, func(_ *os.File) error {
		if err := o.read(ctx, source, false, func(c *sql.Conn, _ *sql.Tx) error { return copyPages(ctx, c, dest) }); err != nil {
			return err
		}
		if err := o.integrity(ctx, dest); err != nil {
			return err
		}
		var err error
		m, err = o.manifest(ctx, dest)
		return err
	})
	if err != nil {
		return HistoryManifest{}, fmt.Errorf("online history snapshot: %w", err)
	}
	return m, nil
}

// Verify checks the digest before SQLite interprets the image.
func (o HistoryOwner) Verify(ctx context.Context, path string, want HistoryManifest) error {
	if want.Format != 1 || want.Schema != serverSchema || want.Profile != o.profile() || want.Bytes <= 0 || len(want.SHA256) != 64 {
		return ErrInvalid
	}
	m, err := o.manifest(ctx, path)
	if err != nil {
		return err
	}
	if m != want {
		return ErrInvalid
	}
	return o.integrity(ctx, path)
}

// RestoreCopy copies a completed offline image only. Never swap a running
// database, replay an old grant, or remove journals to make the copy usable.
func (o HistoryOwner) RestoreCopy(ctx context.Context, source, dest string, m HistoryManifest) error {
	if err := o.Verify(ctx, source, m); err != nil {
		return err
	}
	return newHistoryFile(ctx, dest, func(out *os.File) (err error) {
		in, err := os.Open(source)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, in.Close()) }()
		n, err := io.Copy(out, historyReader{ctx, in})
		if err != nil {
			return err
		}
		if n != m.Bytes {
			return ErrInvalid
		}
		return o.Verify(ctx, dest, m)
	})
}
