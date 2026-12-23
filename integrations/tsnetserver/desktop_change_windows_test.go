//go:build windows && observer_windows_full

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/test/testutil"
)

func TestDesktopReceiverRegistrationBarrier(t *testing.T) {
	lab := newCollectorTestServer(t)
	ctx := lab.ctx
	s := desktopProfiles(filepath.Join(testutil.TempDir(t), "collector"))
	if checkLiteDir(s.base, true) != nil {
		t.Fatal("private profiles")
	}
	slot := func(c liteCredential) desktopChoice {
		t.Helper()
		ch, err := s.choice(ctx, credentialKey(c), false)
		if err != nil || checkLiteDir(ch.root, true) != nil || saveWriter(ctx, ch.root, c) != nil {
			t.Fatal("grant", err)
		}
		return ch
	}
	previous := slot(testDestination(t, "previous", true))
	if err := s.remember(ctx, previous); err != nil {
		t.Fatal(err)
	}
	queue := filepath.Join(previous.root, "pending.sqlite")
	if os.WriteFile(queue, []byte("saved"), 0600) != nil {
		t.Fatal("outbox")
	}
	c := testDestination(t, "srv", true)
	ch := slot(c)
	policy := withProof(lab.base, c)
	request := func(ctx context.Context) (string, error) { return requestCollector(ctx, policy, c) }
	registered := false
	apply := verifiedApplication(s, ch, request, func(ctx context.Context) error {
		if !registered {
			return context.DeadlineExceeded
		}
		return confirmReceiver(ctx, policy, c)
	})
	if state, err := apply(ctx); err != nil || state != "pending" || s.stageApplication(ctx, ch) != nil {
		t.Fatal(state, err)
	}
	if selected, e := s.current(ctx); e != nil || selected != previous {
		t.Fatal("pending replaced existing selection", e)
	}
	if err := lab.cfg.Collectors.Decide(ctx, c.AgentID, "approve", time.Now()); err != nil {
		t.Fatal(err)
	}
	if state, e := apply(ctx); !errors.Is(e, errJoin) || state != "" {
		t.Fatal("registration failure reported active")
	}
	if selected, e := s.current(ctx); e != nil || selected != previous {
		t.Fatal("failure replaced selection", e)
	}
	registered = true
	if state, e := apply(ctx); e != nil || state != "active" {
		t.Fatal(state, e)
	}
	if selected, e := s.current(ctx); e != nil || selected != ch {
		t.Fatal("approved selection not activated", e)
	}
	if data, err := os.ReadFile(queue); err != nil || string(data) != "saved" {
		t.Fatal("original outbox changed")
	}
	if _, err := os.Lstat(filepath.Join(ch.root, "pending.sqlite")); !os.IsNotExist(err) {
		t.Fatal("queue migrated")
	}
	renewal, err := s.choice(ctx, ch.key, true)
	if err != nil || s.stageApplication(ctx, renewal) != nil {
		t.Fatal("renewal stage", err)
	}
	if selected, e := s.current(ctx); e != nil || selected != ch {
		t.Fatal("pending renewal destroyed approved grant", e)
	}
}
