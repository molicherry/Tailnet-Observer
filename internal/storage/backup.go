package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// backupServer runs under the service's exclusive directory lock. SQLite must
// include the committed WAL, and no prior backup may ever be overwritten.
func backupServer(ctx context.Context, db *sql.DB, path string, from int) (err error) {
	return backupSQLite(ctx, db, path, from, 0x544F5356, func(backup *sql.DB) error {
		return verifyServerSchema(ctx, backup, from)
	})
}

func backupSQLite(ctx context.Context, db *sql.DB, path string, from, application int, verify func(*sql.DB) error) (err error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(abs), filepath.Base(abs)+fmt.Sprintf(".before-v%d-*.sqlite", from+1))
	if err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	uri := sqliteFile(file.Name())
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", uri.String()); err != nil {
		return fmt.Errorf("consistent server backup: %w", err)
	}
	uri.RawQuery = "mode=ro"
	backup, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, backup.Close()) }()
	var ok string
	if err := backup.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&ok); err != nil {
		return fmt.Errorf("verify backup integrity: %w", err)
	}
	var app, version int
	if err := backup.QueryRowContext(ctx, "PRAGMA application_id").Scan(&app); err != nil {
		return err
	}
	if err := backup.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if ok != "ok" || app != application || version != from {
		return errors.New("server backup identity or integrity mismatch")
	}
	return verify(backup)
}
