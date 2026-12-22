package server

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Exercise the SQLite and projection paths at the supported source limit.
// Each device deliberately uses the same hostname, boot, session and sequence.
type syntheticWriter struct {
	agent  string
	ns     protocol.NamespaceBinding
	digest [32]byte
}

func requestSyntheticWriter(t *testing.T, f *webTest, node string, at time.Time) syntheticWriter {
	t.Helper()
	digest := sha256.Sum256([]byte(collectorToken()))
	state, err := f.cfg.Collectors.Request(t.Context(), f.cfg.Namespace, node, digest, at)
	if err != nil || state != "pending" {
		t.Fatalf("request %s: %q, %v", node, state, err)
	}
	agent, ns := ingest.CollectorIdentity(f.cfg.Namespace, node, digest)
	return syntheticWriter{agent, ns, digest}
}

func (w syntheticWriter) publish(ctx context.Context, f *webTest, b protocol.TelemetryBatch) error {
	commit := func() error {
		if err := f.db.Register(ctx, w.agent, w.ns.InstanceID, b.Node.Binding); err != nil {
			return err
		}
		ack, err := f.db.Ingest(ctx, &b)
		if err == nil && ack.IdempotencyKey != b.IdempotencyKey {
			return errors.New("ACK was issued for a different source")
		}
		return err
	}
	if w.agent == f.cfg.AgentID {
		return commit()
	}
	return f.cfg.Collectors.WithWriter(ctx, w.agent, w.ns.InstanceID, w.ns.LocalNodeID, w.digest, commit)
}

func TestFullLiteRosterAndRotation(t *testing.T) {
	f, _ := collectorFixture(t, false)
	ctx := t.Context()
	const total = 50
	const restricted, stale = total - 1, total - 2
	now := time.Now().UTC()
	sampleTime := now.Add(-5 * time.Second)
	clock := func() time.Time { return now }
	writers := []syntheticWriter{{agent: f.cfg.AgentID, ns: f.cfg.Namespace}}
	for i := 1; i < total; i++ {
		w := requestSyntheticWriter(t, f, fmt.Sprintf("device-%02d", i), now)
		if err := f.cfg.Collectors.Decide(ctx, w.agent, "approve", now); err != nil {
			t.Fatal(err)
		}
		writers = append(writers, w)
	}
	// Asymmetric, directed samples. A restricted client cannot see the primary.
	visible := func(i, j int) bool { return i != j && !(i == restricted && j == 0) }
	path := func(i, j int) protocol.PathType {
		if i == stale {
			return protocol.PathTypeUnknown
		}
		if i < j {
			return protocol.PathTypeDirectIPv4
		}
		return protocol.PathTypePeerRelay
	}
	results := make(chan error, total)
	for i, w := range writers {
		at := sampleTime
		if i == stale {
			at = now.Add(-2 * time.Minute)
		}
		_, b := collectorSample(w.ns, w.agent, fmt.Sprintf("100.64.1.%d", i+1), "placeholder", protocol.PathTypeDirectIPv4, at)
		observed := b.Node.Peers[1]
		b.Node.Peers = nil
		for j, target := range writers {
			if visible(i, j) {
				p := observed
				p.PeerNodeID = target.ns.LocalNodeID
				if i > j {
					p.PathType = protocol.PathTypePeerRelay
				}
				b.Node.Peers = append(b.Node.Peers, p)
			}
		}
		go func() { results <- w.publish(ctx, f, b) }()
	}
	for range writers {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	if t.Failed() {
		return
	}
	dashboard := &dashboardAPI{db: f.db, cfg: f.cfg, now: clock}
	graph, err := dashboard.topology(ctx)
	if err != nil || len(graph.Sources) != total {
		t.Fatalf("all-source topology: %v", err)
	}
	byNode := make(map[string]int, total)
	for i, w := range writers {
		byNode[w.ns.LocalNodeID] = i
	}
	directions := make(map[edge]bool)
	for _, source := range graph.Sources {
		i, found := byNode[source.NodeID]
		if !found || source.AgentID != writers[i].agent || source.MachineName != "duplicate-name" {
			t.Fatal("source identity collapsed")
		}
		for _, link := range source.Links {
			j, known := byNode[link.Target]
			key := edge{source.NodeID, link.Target}
			if !known || directions[key] || !visible(i, j) || link.Path != path(i, j) ||
				(link.Activity == protocol.ActivityUnknown) != (i == stale) {
				t.Fatalf("wrong network evidence for %v", key)
			}
			directions[key] = true
		}
	}
	if len(directions) != total*(total-1)-1 {
		t.Fatalf("got %d actual directions", len(directions))
	}
	load := func(w syntheticWriter) dashboardView {
		t.Helper()
		v, err := sourceSnapshot(ctx, f.db, f.cfg, w.agent, clock, true)
		if err != nil || v.Roster == nil || len(v.Roster.Sources) != total || len(v.Roster.Pending) != 0 {
			t.Fatalf("invalid roster for %s: %v", w.ns.LocalNodeID, err)
		}
		return v
	}
	for i, w := range writers {
		v := load(w)
		if v.Collector == nil || v.Collector.AgentID != w.agent || v.Collector.NodeID != w.ns.LocalNodeID {
			t.Fatalf("wrong source %d", i)
		}
		links := make(map[string]dashboardLink)
		for _, l := range v.Links {
			links[l.Target] = l
		}
		want := 0
		for j, target := range writers {
			if !visible(i, j) {
				continue
			}
			want++
			l, ok := links[target.ns.LocalNodeID]
			if !ok || l.Path != path(i, j) || (l.Reverse != nil) != visible(j, i) {
				t.Fatalf("wrong evidence or visibility %d -> %d", i, j)
			}
			if r := l.Reverse; r != nil && (r.Target != w.ns.LocalNodeID || r.Path != path(j, i)) {
				t.Fatalf("wrong reverse evidence %d -> %d", j, i)
			}
		}
		if len(v.Links) != want {
			t.Fatalf("source %d: %d links, want %d", i, len(v.Links), want)
		}
	}

	// Rotate one device while all other slots remain occupied. The old
	// snapshot must never fill in for the new approval before its first sample.
	old := writers[1]
	next := requestSyntheticWriter(t, f, old.ns.LocalNodeID, now)
	if err := f.cfg.Collectors.Decide(ctx, next.agent, "approve", now); !errors.Is(err, storage.ErrConflict) {
		t.Fatalf("replaced active writer: %v", err)
	}
	if err := f.cfg.Collectors.Decide(ctx, old.agent, "revoke", now); err != nil {
		t.Fatal(err)
	}
	if err := f.cfg.Collectors.Decide(ctx, next.agent, "approve", now); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveSource(ctx, f.cfg, old.agent, now); !errors.Is(err, storage.ErrLinkUnavailable) {
		t.Fatalf("old selector still active: %v", err)
	}
	graph, err = dashboard.topology(ctx)
	if err != nil || len(graph.Sources) != total {
		t.Fatal("missing topology after credential rotation", err)
	}
	for _, source := range graph.Sources {
		if source.NodeID == next.ns.LocalNodeID && (source.AgentID != next.agent || source.Registered || len(source.Links) != 0) {
			t.Fatal("old topology leaked to new writer")
		}
	}
	if v := load(next); v.Collector != nil || len(v.Links) != 0 {
		t.Fatal("new approval inherited the previous instance")
	}
	reverse := func() *DirectedLink {
		t.Helper()
		for _, l := range load(writers[0]).Links {
			if l.Target == old.ns.LocalNodeID {
				return l.Reverse
			}
		}
		t.Fatal("primary lost its own outgoing observation")
		return nil
	}
	if reverse() != nil {
		t.Fatal("revoked snapshot used as reverse evidence")
	}
	_, b := collectorSample(next.ns, next.agent, "100.64.1.2", f.cfg.Namespace.LocalNodeID, protocol.PathTypeDirectIPv6, now)
	if err := next.publish(ctx, f, b); err != nil {
		t.Fatal(err)
	}
	if r := reverse(); r == nil || r.Path != protocol.PathTypeDirectIPv6 {
		t.Fatal("new report did not replace the revoked reverse direction")
	}
	h, err := f.db.LinkHistory(ctx, next.ns, next.agent, f.cfg.Namespace.LocalNodeID, now.Add(time.Second))
	if err != nil || h.Samples != 1 {
		t.Fatalf("rotated history mixed with old data: %d samples, %v", h.Samples, err)
	}
}
