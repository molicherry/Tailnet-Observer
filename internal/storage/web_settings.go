package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// The origin has its own one-account database. It never acquires a list of
// private readers or the ability to change the sampling policy.
func upgradePrivateWeb(ctx context.Context, tx *sql.Tx, scope string, version int) error {
	if strings.HasPrefix(scope, "origin-web/") {
		if version != 1 {
			return ErrInvalid
		}
		return nil
	}
	if version == 1 {
		_, err := tx.ExecContext(ctx, `CREATE TABLE web_readers (
			username TEXT PRIMARY KEY COLLATE NOCASE NOT NULL CHECK(length(username) BETWEEN 3 AND 32),
			salt BLOB NOT NULL CHECK(length(salt)=16), digest BLOB NOT NULL CHECK(length(digest)=32)
		);
		CREATE TABLE web_preferences (
			id INTEGER PRIMARY KEY CHECK(id=1), seconds INTEGER NOT NULL CHECK(seconds IN (10,15,30))
		);
		INSERT INTO web_preferences(id,seconds) VALUES(1,30);
		PRAGMA user_version=2;`)
		return err
	}
	var n int
	return tx.QueryRowContext(ctx, "SELECT seconds FROM web_preferences WHERE id=1").Scan(&n)
}

func (s *WebAuth) private() bool {
	return s != nil && s.scope != "" && !strings.HasPrefix(s.scope, "origin-web/")
}

func (s *WebAuth) ReportSeconds(ctx context.Context) (int, error) {
	if !s.private() {
		return 0, ErrWebDenied
	}
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT seconds FROM web_preferences WHERE id=1").Scan(&n)
	if err == nil && n != 10 && n != 15 && n != 30 {
		return 0, ErrInvalid
	}
	return n, err
}

func (s *WebAuth) SetReportSeconds(ctx context.Context, from, to int) error {
	if !s.private() || (to != 10 && to != 15 && to != 30) {
		return ErrWebDenied
	}
	return s.update(ctx, "UPDATE web_preferences SET seconds=? WHERE id=1 AND seconds=?", to, from)
}

func (s *WebAuth) Readers(ctx context.Context) ([]string, error) {
	if !s.private() {
		return nil, ErrWebDenied
	}
	rows, err := s.db.QueryContext(ctx, "SELECT username FROM web_readers ORDER BY username LIMIT 17")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if len(names) >= 16 {
			return nil, ErrInvalid
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// LoginRecord returns the owner's real record for unknown names, so the
// caller performs a password check and exact name check in either case.
func (s *WebAuth) LoginRecord(ctx context.Context, owner WebAccount, name string) (WebAccount, bool, error) {
	if !s.private() || owner.Username == "" || name == owner.Username {
		return owner, false, nil
	}
	var u WebAccount
	err := s.db.QueryRowContext(ctx, "SELECT username,salt,digest FROM web_readers WHERE username=?", name).Scan(&u.Username, &u.Salt, &u.Hash)
	if errors.Is(err, sql.ErrNoRows) {
		return owner, false, nil
	}
	if err != nil || len(u.Salt) != 16 || len(u.Hash) != 32 {
		return WebAccount{}, false, ErrInvalid
	}
	return u, true, nil
}

// Changing credentials requires the original verifier in the same SQL
// statement. A deleted reader cannot replace the owner or be revived by reset.
func (s *WebAuth) ManageAccount(ctx context.Context, owner WebAccount, action string, user WebAccount) error {
	if !s.private() || owner.Username == "" || len(owner.Hash) != 32 || user.Username == "" ||
		action != "delete" && (len(user.Salt) != 16 || len(user.Hash) != 32) {
		return ErrWebDenied
	}
	const match = "EXISTS (SELECT 1 FROM web_account WHERE id=1 AND scope=? AND username=? AND digest=?)"
	switch action {
	case "owner":
		return s.update(ctx, `UPDATE web_account SET username=?,salt=?,digest=?
			WHERE id=1 AND scope=? AND username=? AND digest=? AND NOT EXISTS
			(SELECT 1 FROM web_readers WHERE username=?)`,
			user.Username, user.Salt, user.Hash, s.scope, owner.Username, owner.Hash, user.Username)
	case "create":
		return s.update(ctx, `INSERT INTO web_readers(username,salt,digest)
			SELECT ?,?,? WHERE `+match+` AND ?<>? COLLATE NOCASE AND (SELECT count(*) FROM web_readers)<16
			ON CONFLICT(username) DO NOTHING`,
			user.Username, user.Salt, user.Hash, s.scope, owner.Username, owner.Hash, user.Username, owner.Username)
	case "reset":
		return s.update(ctx, "UPDATE web_readers SET salt=?,digest=? WHERE username=? COLLATE BINARY AND "+match,
			user.Salt, user.Hash, user.Username, s.scope, owner.Username, owner.Hash)
	case "delete":
		return s.update(ctx, "DELETE FROM web_readers WHERE username=? COLLATE BINARY AND "+match,
			user.Username, s.scope, owner.Username, owner.Hash)
	}
	return ErrWebDenied
}
