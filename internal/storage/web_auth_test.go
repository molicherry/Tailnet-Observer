package storage

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestWebAccountAtomicAndBound(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "web.sqlite")
	open := func() *WebAuth {
		db, err := OpenWebAuth(ctx, path, "scope")
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	one, two := open(), open()
	if !one.BoundTo("scope") || one.BoundTo("") || two.BoundTo("other") {
		t.Fatal("web scope mismatch")
	}
	a, b := strings.Repeat("a", 32), strings.Repeat("b", 32)
	now := time.Now().UTC()
	account := WebAccount{Username: "owner", Salt: bytes.Repeat([]byte{5}, 16), Hash: bytes.Repeat([]byte{7}, 32)}
	checkClaim := func(fp string, at time.Time, expect error) {
		t.Helper()
		if err := one.ClaimBrowser(ctx, fp, at, account); !errors.Is(err, expect) {
			t.Fatalf("claim returned %v, want %v", err, expect)
		}
	}
	checkClaim(a, now, ErrWebDenied)
	if err := two.AuthorizeBrowser(ctx, a, now); err != nil {
		t.Fatal(err)
	}
	checkClaim(b, now, ErrWebDenied)
	checkClaim(a, now.Add(10*time.Minute), ErrWebDenied)
	if err := two.AuthorizeBrowser(ctx, b, now); err != nil {
		t.Fatal(err)
	}
	checkClaim(a, now, ErrWebDenied)
	var winners atomic.Int32
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			db := []*WebAuth{one, two}[i%2]
			err := db.ClaimBrowser(ctx, b, now, account)
			if err == nil {
				winners.Add(1)
			} else if !errors.Is(err, ErrWebDenied) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if winners.Load() != 1 {
		t.Fatalf("got %d first administrators", winners.Load())
	}
	if err := two.AuthorizeBrowser(ctx, a, now); !errors.Is(err, ErrWebDenied) {
		t.Fatal("setup re-enabled after creating a user")
	}
	if err := errors.Join(one.Close(), two.Close()); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenWebAuth(ctx, path, "other-target"); !errors.Is(err, ErrConflict) {
		t.Fatal("account reused on another target")
	}
	if _, err := Open(ctx, path); err == nil {
		t.Fatal("credentials opened as telemetry")
	}
	db := open()
	user, granted, err := db.Account(ctx, b, now)
	if err != nil || user.Username != account.Username || !bytes.Equal(user.Hash, account.Hash) || granted.After(now) {
		t.Fatal("account or single-use state lost on restart")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := db.Account(cancelled, a, now); !errors.Is(err, context.Canceled) {
		t.Error("ignored cancelled read")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestWebRejectsTelemetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private.sqlite")
	db, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenWebAuth(t.Context(), path, "scope"); !errors.Is(err, ErrInvalid) {
		t.Fatal("opened monitoring database as credentials")
	}
}
