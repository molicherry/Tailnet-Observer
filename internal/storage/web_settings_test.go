package storage

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestUpgradePrivateSettingsAndSerializeAdministrators(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "old.sqlite")
	v1, err := openSQLite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	owner := WebAccount{Username: "owner", Salt: bytes.Repeat([]byte{1}, 16), Hash: bytes.Repeat([]byte{2}, 32)}
	if _, err = v1.ExecContext(ctx, webSchema); err != nil {
		t.Fatal(err)
	}
	if _, err = v1.ExecContext(ctx, "INSERT INTO web_account(id,scope,username,salt,digest) VALUES(1,'a',?,?,?)", owner.Username, owner.Salt, owner.Hash); err != nil {
		t.Fatal(err)
	}
	if e := v1.Close(); e != nil {
		t.Fatal(e)
	}
	open := func() *WebAuth {
		a, e := OpenWebAuth(ctx, path, "a")
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() {
			if e := a.Close(); e != nil {
				t.Error(e)
			}
		})
		return a
	}
	a, b := open(), open()
	actual, _, err := a.Account(ctx, "", time.Now())
	if err != nil || actual.Username != owner.Username || !bytes.Equal(actual.Hash, owner.Hash) {
		t.Fatal("owner did not survive upgrade", err)
	}
	if n, e := a.ReportSeconds(ctx); e != nil || n != 30 {
		t.Fatal(n, e)
	}
	if e := a.SetReportSeconds(ctx, 30, 1); !errors.Is(e, ErrWebDenied) {
		t.Fatal("accepted fast loop")
	}
	var wg sync.WaitGroup
	var writes, accounts atomic.Int32
	for i := range 24 {
		wg.Go(func() {
			db := []*WebAuth{a, b}[i%2]
			if err := db.SetReportSeconds(ctx, 30, 10); err == nil {
				writes.Add(1)
			} else if !errors.Is(err, ErrWebDenied) {
				t.Error(err)
			}
			next := owner
			next.Username = fmt.Sprintf("read-%02d", i)
			if err := db.ManageAccount(ctx, owner, "create", next); err == nil {
				accounts.Add(1)
			} else if !errors.Is(err, ErrWebDenied) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if writes.Load() != 1 || accounts.Load() != 16 {
		t.Fatal(writes.Load(), accounts.Load())
	}
	fresh := open()
	if users, e := fresh.Readers(ctx); e != nil || len(users) != 16 {
		t.Fatal("reader list", e)
	}
	if seconds, e := fresh.ReportSeconds(ctx); e != nil || seconds != 10 {
		t.Fatal("lost settings on reopen")
	}
	next := owner
	next.Username = "replaced"
	if err := a.ManageAccount(ctx, owner, "owner", next); err != nil {
		t.Fatal(err)
	}
	if err := b.ManageAccount(ctx, owner, "owner", owner); !errors.Is(err, ErrWebDenied) {
		t.Fatal("stale owner permitted")
	}
}
func TestOriginNeverGetsPrivatePreferences(t *testing.T) {
	ctx := t.Context()
	a, e := OpenWebAuth(ctx, filepath.Join(t.TempDir(), "public.sqlite"), "origin-web/test")
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if e := a.Close(); e != nil {
			t.Error(e)
		}
	}()
	if _, err := a.Readers(ctx); !errors.Is(err, ErrWebDenied) {
		t.Error("public reader access")
	}
	if err := a.SetReportSeconds(ctx, 30, 10); !errors.Is(err, ErrWebDenied) {
		t.Error("public interval mutation")
	}
	var count int
	if e := a.db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name IN ('web_preferences','web_readers')").Scan(&count); e != nil || count != 0 {
		t.Fatal("private table in public store", e)
	}
}
