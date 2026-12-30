package storage

import (
	"context"
	"crypto/sha256"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestCollectorReplacement(t *testing.T) {
	for _, mode := range []protocol.AgentMode{protocol.AgentModeFull, protocol.AgentModeLite, protocol.AgentModeEmbedded} {
		t.Run(string(mode), func(t *testing.T) {
			ctx, ns := t.Context(), collectorNS()
			at := time.Now().UTC().Truncate(time.Second)
			path := filepath.Join(t.TempDir(), "collectors.sqlite")
			db, other := collectorDB(t, path), collectorDB(t, path)
			request := func(node, label string, writer protocol.AgentMode) string {
				t.Helper()
				digest := sha256.Sum256([]byte(label))
				id, _ := ingest.IdentityForMode(ns, node, digest, writer)
				if state, err := db.RequestMode(ctx, ns, node, digest, at, writer); state != "pending" || err != nil {
					t.Fatalf("request: %s %v", state, err)
				}
				return id
			}
			node := "same-node"
			old := request(node, "previous", mode)
			if err := db.Decide(ctx, old, "approve", at); err != nil {
				t.Fatal(err)
			}
			next := request(node, "next", mode)
			crossNode := request("another-node", "other", mode)
			different := protocol.AgentModeFull
			if mode == different {
				different = protocol.AgentModeLite
			}
			crossMode := request(node, "different", different)
			check := func(oldState, nextState string) {
				t.Helper()
				all, err := other.List(ctx, at, true)
				if err != nil || len(all) != 4 {
					t.Fatalf("grants: %v (%d)", err, len(all))
				}
				g := map[string]CollectorGrant{}
				for _, grant := range all {
					g[grant.AgentID] = grant
				}
				if g[old].State != oldState || g[next].State != nextState ||
					g[crossMode].State != "pending" || g[crossNode].State != "pending" ||
					(g[old].RevokedAt != nil) != (oldState == "revoked") ||
					(g[next].DecidedAt != nil) != (nextState == "active") {
					t.Fatalf("wrong grant changes: %v", g)
				}
			}
			for _, tc := range []struct {
				node, before, after string
				now                 time.Time
				want                error
			}{
				{node, old, crossMode, at, ErrInvalid},
				{node, old, crossNode, at, ErrConflict},
				{node, old, old, at, ErrInvalid},
				{node, "primary", next, at, ErrInvalid},
				{node, next, old, at, ErrConflict},
				{"another-node", old, next, at, ErrConflict},
				{"", old, next, at, ErrInvalid},
				{node, old, next, at.Add(-time.Second), ErrConflict},
				{node, old, next, at.Add(CollectorRequestTTL), ErrConflict},
				{node, old, next, time.Time{}, ErrInvalid},
			} {
				if err := db.Replace(ctx, tc.node, tc.before, tc.after, tc.now); !errors.Is(err, tc.want) {
					t.Fatalf("replacement unexpectedly returned %v, want %v", err, tc.want)
				}
				check("active", "pending")
			}
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			if err := db.Replace(cancelled, node, old, next, at); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			// Fail only the second write, after a successful revocation.
			if _, err := db.db.ExecContext(ctx, "CREATE TRIGGER fail_replacement BEFORE UPDATE OF state ON grants WHEN NEW.state='active' BEGIN SELECT RAISE(ABORT,'synthetic failure'); END"); err != nil {
				t.Fatal(err)
			}
			if err := db.Replace(ctx, node, old, next, at); err == nil || errors.Is(err, ErrConflict) {
				t.Fatalf("second write failure not surfaced: %v", err)
			}
			check("active", "pending")
			if _, err := db.db.ExecContext(ctx, "DROP TRIGGER fail_replacement"); err != nil {
				t.Fatal(err)
			}
			// Two paired browsers, one reviewed pair, only one commit.
			start, results := make(chan struct{}), make(chan error, 2)
			for _, handle := range []*CollectorAccess{db, other} {
				go func() {
					<-start
					results <- handle.Replace(ctx, node, old, next, at)
				}()
			}
			close(start)
			first, second := <-results, <-results
			if !(first == nil && errors.Is(second, ErrConflict) || second == nil && errors.Is(first, ErrConflict)) {
				t.Fatalf("competing decisions: %v / %v", first, second)
			}
			check("revoked", "active")
			if err := db.Decide(ctx, old, "approve", at); !errors.Is(err, ErrConflict) {
				t.Fatalf("old credential reactivated: %v", err)
			}
			check("revoked", "active")
		})
	}
}
