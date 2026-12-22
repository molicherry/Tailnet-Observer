package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// WebAuth is a separate credential store (ADR-0012, ADR-0056).
// A machine token or a telemetry backup must never serve as a Web login.
type WebAuth struct {
	db    *sql.DB
	scope string
}

type WebAccount struct {
	Username   string
	Salt, Hash []byte
}

var ErrWebDenied = errors.New("web setup denied")

const webSchema = `
PRAGMA application_id = 0x544F5741;
CREATE TABLE web_account (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	scope TEXT NOT NULL,
	permit TEXT NOT NULL DEFAULT '',
	deadline INTEGER NOT NULL DEFAULT 0,
	username TEXT NOT NULL DEFAULT '',
	salt BLOB, digest BLOB,
	CHECK ((username='' AND salt IS NULL AND digest IS NULL) OR
		(username<>'' AND length(salt)=16 AND length(digest)=32 AND permit='' AND deadline=0))
);
PRAGMA user_version = 1;`

// OpenWebAuth requires a private path checked by the service. Scope changes
// fail closed, including a move from Scheme A to Scheme C.
func OpenWebAuth(ctx context.Context, path, scope string) (*WebAuth, error) {
	if scope == "" {
		return nil, ErrInvalid
	}
	db, err := openSQLite(ctx, path)
	if err != nil {
		return nil, err
	}
	err = transact(ctx, db, func(tx *sql.Tx) error {
		var version, app, count int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, "PRAGMA application_id").Scan(&app); err != nil {
			return err
		}
		if app == 0 && version == 0 {
			if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_schema").Scan(&count); err != nil {
				return err
			}
			if count != 0 {
				return ErrInvalid
			}
			if _, err := tx.ExecContext(ctx, webSchema); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "INSERT INTO web_account(id,scope) VALUES(1,?)", scope)
			if err != nil {
				return err
			}
			return upgradePrivateWeb(ctx, tx, scope, 1)
		}
		if app != 0x544F5741 || version != 1 && version != 2 {
			return ErrInvalid
		}
		var stored string
		if err := tx.QueryRowContext(ctx, "SELECT scope FROM web_account WHERE id=1").Scan(&stored); err != nil {
			return err
		}
		if scope != stored {
			return ErrConflict
		}
		return upgradePrivateWeb(ctx, tx, scope, version)
	})
	if err != nil {
		return nil, errors.Join(fmt.Errorf("open web account: %w", err), db.Close())
	}
	return &WebAuth{db: db, scope: scope}, nil
}

func (s *WebAuth) Close() error { return s.db.Close() }

func (s *WebAuth) BoundTo(scope string) bool {
	return scope != "" && s.scope == scope
}

// AuthorizeBrowser is called only from the local service CLI. A new permit
// replaces the previous one, and can never modify an existing account.
func (s *WebAuth) AuthorizeBrowser(ctx context.Context, fingerprint string, now time.Time) error {
	if strings.HasPrefix(s.scope, "origin-web/") || len(fingerprint) != 32 {
		return ErrWebDenied
	}
	return s.update(ctx, `UPDATE web_account SET permit=?,deadline=?
		WHERE id=1 AND scope=? AND username=''`, fingerprint, now.Add(10*time.Minute).Unix(), s.scope)
}

func (s *WebAuth) Account(ctx context.Context, fingerprint string, now time.Time) (WebAccount, time.Time, error) {
	var user WebAccount
	var deadline int64
	err := s.db.QueryRowContext(ctx, `SELECT username,salt,digest,
		CASE WHEN permit<>'' AND permit=? AND deadline>? THEN deadline ELSE 0 END
		FROM web_account WHERE id=1 AND scope=?`,
		fingerprint, now.Unix(), s.scope).Scan(&user.Username, &user.Salt, &user.Hash, &deadline)
	if err != nil {
		return WebAccount{}, time.Time{}, fmt.Errorf("read web account: %w", err)
	}
	if user.Username != "" && (len(user.Salt) != 16 || len(user.Hash) != 32) {
		return WebAccount{}, time.Time{}, ErrInvalid
	}
	return user, time.Unix(deadline, 0), nil
}

// ClaimBrowser consumes the exact permit in the same statement as account
// creation. Neither a concurrent request nor another CLI can replace it.
func (s *WebAuth) ClaimBrowser(ctx context.Context, fingerprint string, now time.Time, user WebAccount) error {
	if strings.HasPrefix(s.scope, "origin-web/") || len(fingerprint) != 32 || user.Username == "" || len(user.Salt) != 16 || len(user.Hash) != 32 {
		return ErrWebDenied
	}
	return s.update(ctx, `UPDATE web_account SET permit='',deadline=0,username=?,salt=?,digest=?
		WHERE id=1 AND scope=? AND username='' AND permit=? AND deadline>?`,
		user.Username, user.Salt, user.Hash, s.scope, fingerprint, now.Unix())
}

// InitializeOriginAccount is for the local CLI only. The separate scope prefix
// prevents this path from bypassing first-browser approval on a private store.
func (s *WebAuth) InitializeOriginAccount(ctx context.Context, user WebAccount) error {
	if !strings.HasPrefix(s.scope, "origin-web/") || user.Username == "" || len(user.Salt) != 16 || len(user.Hash) != 32 {
		return ErrWebDenied
	}
	return s.update(ctx, `UPDATE web_account SET username=?,salt=?,digest=?
		WHERE id=1 AND scope=? AND username='' AND permit='' AND deadline=0`, user.Username, user.Salt, user.Hash, s.scope)
}

func (s *WebAuth) update(ctx context.Context, stmt string, args ...any) error {
	res, err := s.db.ExecContext(ctx, stmt, args...)
	if err != nil {
		return fmt.Errorf("write web account: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("verify web account update: %w", err)
	}
	if n != 1 {
		return ErrWebDenied
	}
	return nil
}
