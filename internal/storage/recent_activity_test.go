package storage

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestRecentActivityIsBounded(t *testing.T) {
	const peer = "peer.test"
	ctx := t.Context()
	s := mustOpen(t, filepath.Join(t.TempDir(), "events.sqlite"))
	agent, ns := ingest.IdentityForMode(testNS, testNS.LocalNodeID, sha256.Sum256([]byte("activity fixture")), protocol.AgentModeFull)
	start := time.Now().UTC().Truncate(time.Second).Add(-55 * time.Minute)
	if err := s.Register(ctx, agent, ns.InstanceID, frameBatch(start, 1).Node.Binding); err != nil {
		t.Fatal(err)
	}
	var cursor full.Cursor
	p := protocol.PathTypeDirectIPv4
	var last time.Time
	for i := 0; i < history.MaxChanges+4; i++ {
		b := frameBatch(start, i+1)
		last = b.Node.LatestDiagnostic.CapturedAt
		b.IdempotencyKey.AgentID, b.IdempotencyKey.InstanceID, b.TargetNamespaceKey = agent, ns.InstanceID, ns.Key()
		b.Node.OS = "linux"
		paths := map[protocol.PathType]protocol.PathCounters{}
		for _, kind := range protocol.CorePaths() {
			paths[kind] = protocol.PathCounters{}
		}
		f := full.Frame{Self: ns.LocalNodeID, Revision: ingest.FullRevision, Source: "mc-0123456789abcdef0123456789abcdef", Cursor: uint64(i)}
		if i > 0 {
			prev := p
			p = protocol.PathTypeDERP
			if prev == p {
				p = protocol.PathTypeDirectIPv4
			}
			f.Events = []full.Change{{Peer: peer, Sequence: uint64(i), At: last, Previous: prev, Current: p}}
		}
		b.Node.Peers[0].PathType = p
		f.Peers = map[string]protocol.CorePeer{peer: {Generation: 1, Selected: p, Paths: paths}}
		if err := cursor.Attach(b, f); err != nil {
			t.Fatal(err)
		}
		saveFrame(t, s, b)
	}
	now := last.Add(time.Second)
	read := func() *RecentActivity {
		t.Helper()
		group, err := s.ActivityForVisiblePeers(ctx, ns, agent, []string{peer}, last, now)
		if err != nil || group == nil {
			t.Fatal("read failed", err)
		}
		return group
	}
	group := read()
	if !group.Limited || len(group.Items) != history.MaxChanges {
		t.Fatal("no cap")
	}
	for i, item := range group.Items {
		if !item.At.Equal(last.Add(-time.Duration(i)*30*time.Second)) || item.Target != peer ||
			(i%2 == 0) != (item.Event == protocol.EventPathDegraded && item.Severity == protocol.SeverityWarn) {
			t.Fatal("unexpected order, severity or duplicate")
		}
	}
	raw, err := json.Marshal(group)
	if err != nil {
		t.Fatal(err)
	}
	for _, hidden := range []string{"session", "source_node_id", "counter_source", "machine_name", "tailnet_id", "instance_id", "agent_id", "payload", "attributes", "100.64."} {
		if strings.Contains(string(raw), hidden) {
			t.Fatal("unexpected field in allowlist", hidden)
		}
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE events SET quarantined=1 WHERE core_observed_ns>?`, last.Add(-90*time.Second).UnixNano()); err != nil {
		t.Fatal(err)
	}
	group = read()
	if group.Limited || len(group.Items) != history.MaxChanges || !group.Items[0].At.Equal(last.Add(-90*time.Second)) {
		t.Fatal("quarantine counted or returned")
	}
	if group, err := s.ActivityForVisiblePeers(ctx, ns, agent, []string{"different"}, last, now); err != nil || len(group.Items) != 0 || group.Limited {
		t.Fatal("invisible rows leaked")
	}
	stamp := last.Add(-90 * time.Second).UnixNano()
	var original []byte
	if err := s.db.QueryRowContext(ctx, `SELECT payload FROM events WHERE core_observed_ns=?`, stamp).Scan(&original); err != nil {
		t.Fatal(err)
	}
	for name, corrupt := range map[string]func(*protocol.Event){
		"severity": func(e *protocol.Event) { e.Severity = "critical" },
		"session":  func(e *protocol.Event) { e.SessionID += "-other" },
		"sequence": func(e *protocol.Event) { e.Sequence++ },
		"counter":  func(e *protocol.Event) { e.CounterSourceID += "-other" },
		"mixed": func(e *protocol.Event) {
			e.Path.Current = protocol.PathTypeMixed
			e.Event, e.Severity = protocol.EventPathChanged, protocol.SeverityInfo
		},
	} {
		t.Run(name, func(t *testing.T) {
			var event protocol.Event
			if err := json.Unmarshal(original, &event); err != nil {
				t.Fatal(err)
			}
			corrupt(&event)
			value, err := json.Marshal(event)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.ExecContext(ctx, `UPDATE events SET payload=? WHERE core_observed_ns=?`, value, stamp); err != nil {
				t.Fatal(err)
			}
			if group, err := s.ActivityForVisiblePeers(ctx, ns, agent, []string{peer}, last, now); !errors.Is(err, ErrInvalid) || group != nil {
				t.Fatal("untrusted event evidence", err)
			}
		})
	}
	closed, cancel := context.WithCancel(ctx)
	cancel()
	if group, err := s.ActivityForVisiblePeers(closed, ns, agent, []string{peer}, last, now); !errors.Is(err, context.Canceled) || group != nil {
		t.Fatal("ignored cancellation")
	}
}
