//go:build integration

package lite

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// 50 logical nodes, 10 independent local outboxes, 10 active directions per
// sender. Feed one real SQLite receiver under simultaneous replay. This is
// accelerated synthetic load, not a network throughput or RSS comparison.
const (
	labNodes   = 50
	labWriters = 10
	labActive  = 10
	labFrames  = 4
)

func labInput(t testing.TB, i int) (protocol.NodeSnapshot, full.Frame, string, protocol.NamespaceBinding) {
	t.Helper()
	self := fmt.Sprintf("lab-%02d", i)
	st := status{BackendState: "Running", Self: peer{ID: self, OS: "linux", TailscaleIPs: []string{fmt.Sprintf("100.64.0.%d", i+1)}}, Peer: make(map[string]peer)}
	f := full.Frame{Revision: ingest.FullRevision, Source: fmt.Sprintf("mc-%032x", i+1), Self: self, Peers: make(map[string]protocol.CorePeer)}
	for j := 1; j < labNodes; j++ {
		id := fmt.Sprintf("lab-%02d", (i+j)%labNodes)
		active := j <= labActive
		st.Peer[id] = peer{ID: id, Active: &active}
		paths := make(map[protocol.PathType]protocol.PathCounters)
		for _, p := range protocol.CorePaths() {
			paths[p] = protocol.PathCounters{}
		}
		sel := protocol.PathTypeUnknown
		if active {
			sel = protocol.PathTypeDirectIPv4
		}
		f.Peers[id] = protocol.CorePeer{Generation: 1, Selected: sel, Paths: paths}
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	node, err := ParseStatus(raw, "network")
	if err != nil || len(node.Peers) != labNodes-1 {
		t.Fatal("parse lab topology", err)
	}
	agent, ns := ingest.WriterIdentity(protocol.NamespaceBinding{ServerNodeID: "lab-49", ServerURL: "http://100.64.0.50:8080", TailnetID: "network", Channel: protocol.TransportModeSchemeATailnetHTTP}, self, sha256.Sum256([]byte("synthetic-"+self)), true)
	return node, f, agent, ns
}

func makeLabBatch(s *sampler, q *outbox, n protocol.NodeSnapshot, f full.Frame, now time.Time) (*protocol.TelemetryBatch, error) {
	b := s.batch(q, n, now)
	b.Node.LatestDiagnostic.OfflineCacheStatus = protocol.OfflineCacheEmpty
	for _, p := range f.Peers {
		if p.Selected.IsCorePath() {
			p.Paths[p.Selected] = protocol.PathCounters{TxBytes: s.seq * 128, RxBytes: s.seq * 64, TxPackets: 2 * s.seq, RxPackets: s.seq}
		}
	}
	if err := s.core.Attach(b, f); err != nil {
		return nil, err
	}
	return b, nil
}

func TestFullOfflineLoad(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "lab.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	start := time.Now().UTC().Add(-2 * time.Hour)
	var boxes []*outbox
	var rawSize int64
	var gzSize int
	for i := range labWriters {
		n, f, agent, ns := labInput(t, i)
		q := testOutbox(t, ContinuousConfig{Namespace: ns, AgentID: agent, QueuePath: filepath.Join(t.TempDir(), "outbox.sqlite")})
		boxes = append(boxes, q)
		if err := db.Register(ctx, agent, ns.InstanceID, n.Binding); err != nil {
			t.Fatal(err)
		}
		s := newSampler()
		s.start = start
		for j := range labFrames {
			now := start.Add(time.Duration(j) * sampleInterval)
			b, err := makeLabBatch(s, q, n, f, now)
			if err != nil {
				t.Fatal(err)
			}
			if gap, err := q.record(ctx, now, b); err != nil || gap {
				t.Fatal("unexpected gap under nominal load", err)
			}
			data, err := encodePending(b)
			if err != nil {
				t.Fatal(err)
			}
			rawSize += int64(len(data))
			var out bytes.Buffer
			gz := gzip.NewWriter(&out)
			if _, err := gz.Write(data); errors.Join(err, gz.Close()) != nil {
				t.Fatal("compress sample")
			}
			gzSize += out.Len()
		}
	}
	barrier := make(chan struct{})
	var group sync.WaitGroup
	for _, q := range boxes {
		group.Go(func() {
			<-barrier
			for j := range labFrames {
				id, b, err := q.first(ctx, time.Now())
				if err != nil || b == nil || b.IdempotencyKey.Sequence != uint64(j+1) {
					t.Error("bad queue order", err)
					return
				}
				for range 2 {
					// The transport supplies a new send clock for each attempt.
					b.SentAt = time.Now().UTC()
					b.ClockExchange = &protocol.ClockExchangeWire{T1: b.SentAt}
					ack, err := db.Ingest(ctx, b)
					if err != nil || ack.IdempotencyKey != b.IdempotencyKey || ack.BatchID != b.BatchID || ack.AckedThroughSeq != uint64(j+1) {
						t.Error("ingest/repeat", err)
						return
					}
				}
				if err := q.acknowledge(ctx, id); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	begin := time.Now()
	close(barrier)
	group.Wait()
	elapsed := time.Since(begin)
	for i, q := range boxes {
		if _, b, err := q.first(ctx, time.Now()); err != nil || b != nil {
			t.Fatal("undrained backlog", err)
		}
		for j := 1; j <= labActive; j++ {
			h, err := db.LinkHistory(ctx, q.ns, q.agent, fmt.Sprintf("lab-%02d", i+j), time.Now().UTC())
			if err != nil || h.Samples != labFrames || h.Traffic == nil || h.Traffic.Intervals != labFrames-1 || h.Traffic.Breaks != 0 || len(h.Traffic.Paths) != 4 {
				t.Fatal("lost frames during concurrent replay", err)
			}
			for _, p := range h.Traffic.Paths {
				var intervals uint64
				if p.Path == protocol.PathTypeDirectIPv4 {
					intervals = labFrames - 1
				}
				if p.TxBytes != intervals*128 || p.RxBytes != intervals*64 || p.TxPackets != intervals*2 || p.RxPackets != intervals {
					t.Fatal("counter attribution or deduplication failure")
				}
			}
		}
	}
	t.Logf("LAB writers=%d nodes=%d links=%d commits=%d repeats=%d elapsed_ms=%d payload_B=%d gzip_B=%d", labWriters, labNodes, labWriters*labActive, labWriters*labFrames, labWriters*labFrames, elapsed.Milliseconds(), rawSize, gzSize)
}

func BenchmarkFullSnapshot(b *testing.B) {
	n, f, agent, ns := labInput(b, 0)
	q := &outbox{agent: agent, ns: ns}
	s := newSampler()
	b.ReportAllocs()
	for b.Loop() {
		batch, err := makeLabBatch(s, q, n, f, time.Now())
		if err != nil {
			b.Fatal(err)
		}
		raw, err := encodePending(batch)
		if err != nil {
			b.Fatal(err)
		}
		b.SetBytes(int64(len(raw)))
	}
}
