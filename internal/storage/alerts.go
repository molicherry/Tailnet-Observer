package storage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"

	"github.com/molicherry/Tailnet-Observer/internal/alerts"
)

// AlertLog owns a bounded, single versioned document. Keeping policy, open
// incidents and closures in one transaction prevents loss of a concurrent
// acknowledgement. This is never the telemetry or web-account database.
type AlertLog struct {
	db    *sql.DB
	scope string
}

const alertSchema = `PRAGMA application_id=0x544f414c;
PRAGMA user_version=1;
CREATE TABLE local_alerts(
 id INTEGER PRIMARY KEY CHECK (id=1),
 scope TEXT NOT NULL CHECK (length(scope)=64),
 body BLOB NOT NULL CHECK (length(body) BETWEEN 1 AND 2097152)
);`

func OpenAlertLog(ctx context.Context, path, scope string) (*AlertLog, error) {
	if !alerts.Digest(scope) {
		return nil, ErrInvalid
	}
	db, err := openSQLite(ctx, path)
	if err != nil {
		return nil, err
	}
	log := &AlertLog{db, scope}
	err = transact(ctx, db, func(tx *sql.Tx) error {
		var app, version int
		if e := tx.QueryRowContext(ctx, "PRAGMA application_id").Scan(&app); e != nil {
			return e
		}
		if e := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); e != nil {
			return e
		}
		if app == 0 && version == 0 {
			var n int
			if e := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&n); e != nil {
				return e
			}
			if n != 0 {
				return ErrInvalid
			}
			body, e := json.Marshal(alerts.Initial())
			if e != nil {
				return e
			}
			if _, e := tx.ExecContext(ctx, alertSchema); e != nil {
				return e
			}
			_, e = tx.ExecContext(ctx, "INSERT INTO local_alerts(id,scope,body) VALUES(1,?,?)", scope, body)
			return e
		}
		if app != 0x544f414c || version != 1 {
			return ErrInvalid
		}
		_, _, e := log.read(ctx, tx)
		return e
	})
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return log, nil
}
func (l *AlertLog) BoundTo(scope string) bool { return l != nil && l.scope != "" && l.scope == scope }
func (l *AlertLog) Close() error              { return l.db.Close() }

func (l *AlertLog) read(ctx context.Context, tx interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (alerts.State, []byte, error) {
	var raw []byte
	var s alerts.State
	if err := tx.QueryRowContext(ctx, "SELECT body FROM local_alerts WHERE id=1 AND scope=? AND length(body) BETWEEN 1 AND 2097152", l.scope).Scan(&raw); err != nil {
		return s, nil, err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&s) != nil || d.Decode(&struct{}{}) != io.EOF || !s.Valid() {
		return alerts.State{}, nil, ErrInvalid
	}
	return s, raw, nil
}

func (l *AlertLog) Read(ctx context.Context) (alerts.State, error) {
	s, _, err := l.read(ctx, l.db)
	return s, err
}

// Change must perform no I/O. SQLite serializes writers. Identical snapshots
// produce no write, including on idle dashboards.
func (l *AlertLog) Change(ctx context.Context, change func(*alerts.State) error) error {
	return transact(ctx, l.db, func(tx *sql.Tx) error {
		s, before, err := l.read(ctx, tx)
		if err != nil {
			return err
		}
		if err = change(&s); err != nil {
			return err
		}
		if !s.Valid() {
			return ErrInvalid
		}
		next, err := json.Marshal(s)
		if err != nil {
			return err
		}
		if bytes.Equal(before, next) {
			return nil
		}
		r, err := tx.ExecContext(ctx, "UPDATE local_alerts SET body=? WHERE id=1 AND scope=? AND body=?", next, l.scope, before)
		if err != nil {
			return err
		}
		if n, e := r.RowsAffected(); e != nil || n != 1 {
			return alerts.ErrConflict
		}
		return nil
	})
}
