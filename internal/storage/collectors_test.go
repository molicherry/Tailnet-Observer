package storage

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func collectorDB(t *testing.T, path string) *CollectorAccess {
	t.Helper()
	a, err := OpenCollectorAccess(t.Context(), path, "one-scope")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	return a
}

func collectorNS() protocol.NamespaceBinding {
	return protocol.NamespaceBinding{ServerNodeID: "server", LocalNodeID: "primary", TailnetID: "network", InstanceID: "first",
		ServerURL: "http://100.64.0.8:8080", Channel: protocol.TransportModeSchemeATailnetHTTP}
}

func TestCollectorGrantLifecycle(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "collectors.sqlite")
	s := collectorDB(t, path)
	now := time.Now().UTC().Truncate(time.Second)
	ns := collectorNS()
	if other, err := OpenCollectorAccess(ctx, path, "wrong-scope"); !errors.Is(err, ErrConflict) || other != nil {
		t.Fatal("store opened for another pairing")
	}
	if !s.BoundTo("one-scope") || s.BoundTo("") {
		t.Fatal("bad scope")
	}
	request := func(node, label string, at time.Time, want string, expect error) string {
		t.Helper()
		d := sha256.Sum256([]byte(label))
		state, err := s.Request(ctx, ns, node, d, at)
		if state != want || !errors.Is(err, expect) {
			t.Fatalf("state=%q err=%v want=%q %v", state, err, want, expect)
		}
		agent, _ := ingest.CollectorIdentity(ns, node, d)
		return agent
	}
	for _, node := range []string{"server", "../other", ""} {
		request(node, "bad", now, "", ErrInvalid)
	}
	expired := request("extra", "alpha", now, "pending", nil)
	request("extra", "alpha", now.Add(9*time.Minute), "pending", nil)
	request("other", "alpha", now, "", ErrCollectorDenied)
	request("extra", "beta", now, "", ErrConflict)
	deadline := now.Add(CollectorRequestTTL)
	if err := s.Decide(ctx, expired, "approve", deadline); !errors.Is(err, ErrCollectorDenied) {
		t.Fatal("expired approval accepted")
	}
	request("extra", "alpha", deadline, "", ErrCollectorDenied)
	if g, err := s.List(ctx, deadline, false); err != nil || len(g) != 0 {
		t.Fatal("expired request remained active")
	}
	denied := request("extra", "beta", deadline, "pending", nil)
	if err := s.Decide(ctx, denied, "deny", deadline); err != nil {
		t.Fatal(err)
	}
	request("extra", "beta", deadline, "", ErrCollectorDenied)
	active := request("extra", "gamma", deadline, "pending", nil)
	if err := s.Decide(ctx, active, "approve", deadline); err != nil {
		t.Fatal(err)
	}
	request("extra", "gamma", deadline.Add(24*time.Hour), "active", nil)
	next := request("extra", "delta", deadline, "pending", nil)
	if err := s.Decide(ctx, next, "approve", deadline); !errors.Is(err, ErrConflict) {
		t.Fatal("duplicate active source allowed")
	}
	if err := s.Decide(ctx, active, "revoke", deadline); err != nil {
		t.Fatal(err)
	}
	request("extra", "gamma", deadline, "", ErrCollectorDenied)
	if err := s.Decide(ctx, next, "approve", deadline); err != nil {
		t.Fatal(err)
	}
	reopened := collectorDB(t, path)
	all, err := reopened.List(ctx, deadline, true)
	if err != nil || len(all) != 4 {
		t.Fatalf("missing audit history %v %v", all, err)
	}
	got := map[string]string{}
	for _, g := range all {
		got[g.AgentID] = g.State
	}
	if got[expired] != "expired" || got[denied] != "denied" || got[active] != "revoked" || got[next] != "active" {
		t.Fatal("state changed across reopen")
	}
	raw, err := json.Marshal(all)
	if err != nil || strings.Contains(string(raw), "digest") || strings.Contains(string(raw), "gamma") {
		t.Fatal("credential in grant projection")
	}
	live, err := reopened.List(ctx, deadline, false)
	if err != nil || len(live) != 1 || live[0].AgentID != next || live[0].DecidedAt == nil || live[0].ExpiresAt != nil {
		t.Fatal("inactive grants visible")
	}
	for _, id := range []string{denied, expired, active} {
		if err := s.Decide(ctx, id, "approve", deadline); err == nil {
			t.Fatal("stale decision accepted")
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.Decide(canceled, next, "revoke", deadline); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled decision: %v", err)
	}
}

func TestCollectorConcurrentWritersAndLocalRevocation(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "collectors.sqlite")
	handles := [2]*CollectorAccess{collectorDB(t, path), collectorDB(t, path)}
	ns := collectorNS()
	at := time.Now().UTC()
	digest := sha256.Sum256([]byte("isolated source"))
	id, binding := ingest.CollectorIdentity(ns, "node", digest)
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			if state, err := handles[i%2].Request(ctx, ns, "node", digest, at); err != nil || state != "pending" {
				t.Errorf("concurrent retry: %v %v", state, err)
			}
		})
	}
	wg.Wait()
	a, cli := handles[0], handles[1]
	if err := cli.Decide(ctx, id, "approve", at); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []struct {
		agent, instance, node string
		digest                [32]byte
	}{
		{"other", binding.InstanceID, "node", digest}, {id, "other", "node", digest}, {id, binding.InstanceID, "other", digest}, {id, binding.InstanceID, "node", sha256.Sum256([]byte("other"))},
	} {
		if !errors.Is(a.Check(ctx, bad.agent, bad.instance, bad.node, bad.digest), ErrCollectorDenied) {
			t.Fatal("wrong binding passed")
		}
	}
	rollback := errors.New("monitoring db rejected batch")
	if err := a.WithWriter(ctx, id, binding.InstanceID, "node", digest, func() error { return rollback }); !errors.Is(err, rollback) {
		t.Fatal("commit error hidden")
	}
	revoke := make(chan error, 1)
	err := a.WithWriter(ctx, id, binding.InstanceID, "node", digest, func() error {
		started := make(chan struct{})
		go func() { close(started); revoke <- cli.Decide(ctx, id, "revoke", at) }()
		<-started
		select {
		case err := <-revoke:
			t.Fatalf("revoke passed an in-flight commit: %v", err)
		case <-time.After(30 * time.Millisecond):
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-revoke; err != nil {
		t.Fatal(err)
	}
	if err := a.WithWriter(ctx, id, binding.InstanceID, "node", digest, func() error { t.Fatal("post-revocation commit"); return nil }); !errors.Is(err, ErrCollectorDenied) {
		t.Fatal(err)
	}
}

func TestCollectorBounds(t *testing.T) {
	ctx := t.Context()
	a := collectorDB(t, filepath.Join(t.TempDir(), "collectors.sqlite"))
	at, ns := time.Now().UTC(), collectorNS()
	if err := a.ImportPairedLite(ctx, "one-scope", ns, "first", sha256.Sum256([]byte("paired"))); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i := range maxPendingCollectors + 1 {
		node := fmt.Sprintf("node-%d", i)
		d := sha256.Sum256([]byte(node))
		_, err := a.Request(ctx, ns, node, d, at)
		if i == maxPendingCollectors {
			if !errors.Is(err, ErrCollectorLimit) {
				t.Fatalf("pending limit: %v", err)
			}
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		id, _ := ingest.CollectorIdentity(ns, node, d)
		ids = append(ids, id)
	}
	for i, id := range ids {
		err := a.Decide(ctx, id, "approve", at)
		if i+1 < MaxCollectors && err != nil || i+1 >= MaxCollectors && !errors.Is(err, ErrCollectorLimit) {
			t.Fatalf("active count %d: %v", i, err)
		}
	}
	digest := sha256.Sum256([]byte("replacement at capacity"))
	if state, err := a.Request(ctx, ns, "node-0", digest, at); err != nil || state != "pending" {
		t.Fatalf("replacement at capacity: %s %v", state, err)
	}
	next, _ := ingest.CollectorIdentity(ns, "node-0", digest)
	if err := a.Replace(ctx, "node-0", ids[0], next, at); err != nil {
		t.Fatal(err)
	}
	if err := a.Decide(ctx, ids[MaxCollectors-1], "approve", at); !errors.Is(err, ErrCollectorLimit) {
		t.Fatalf("replacement freed an extra slot: %v", err)
	}
	if err := a.Decide(ctx, "first", "revoke", at); err != nil {
		t.Fatal(err)
	}
	if err := a.Decide(ctx, ids[MaxCollectors-1], "approve", at); err != nil {
		t.Fatal("revoked slot was not released", err)
	}
	store := mustOpen(t, filepath.Join(t.TempDir(), "private.sqlite"))
	for _, list := range [][]string{nil, make([]string, MaxCollectors+1)} {
		if _, err := store.AuthorizedNodes(ctx, ns.TailnetID, list); !errors.Is(err, ErrInvalid) {
			t.Fatal("invalid allowlist passed")
		}
	}
}
