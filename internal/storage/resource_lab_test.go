//go:build integration && resourcelab

package storage

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const (
	labWriters = 10
	labClients = 50
	labSamples = 31
	labWarmup  = 5
)

func labNode(i int) string    { return fmt.Sprintf("node-%02d", i) }
func labAddress(i int) string { return fmt.Sprintf("100.64.1.%d", i+1) }

type labWriter struct {
	owner   HistoryOwner
	index   int
	cursor  full.Cursor
	samples []time.Duration
}

func labCollector(index int) *labWriter {
	base := testNS
	base.ServerNodeID = labNode(labClients - 1)
	base.ServerURL = "http://" + labAddress(labClients-1) + ":8080"
	node := labNode(index)
	id, ns := ingest.IdentityForMode(base, node, sha256.Sum256([]byte("fixture/"+node)), protocol.AgentModeFull)
	return &labWriter{owner: HistoryOwner{AgentID: id, Namespace: ns, ReaderNodeID: "viewer", Mode: "host"}, index: index, cursor: full.Cursor{IncludePassive: true}}
}

func (w *labWriter) batch(start time.Time, seq int) (*protocol.TelemetryBatch, error) {
	b := frameBatch(start, seq)
	ns := w.owner.Namespace
	b.IdempotencyKey.AgentID, b.IdempotencyKey.InstanceID, b.TargetNamespaceKey = w.owner.AgentID, ns.InstanceID, ns.Key()
	b.Node.Hostname, b.Node.OS = ns.LocalNodeID, "linux"
	b.Node.Binding.NodeID, b.Node.Binding.TailnetIPv4 = ns.LocalNodeID, labAddress(w.index)
	b.Node.LatestDiagnostic.NodeID = ns.LocalNodeID
	f := full.Frame{Self: ns.LocalNodeID, Revision: ingest.FullRevision, Source: fmt.Sprintf("mc-%032x", w.index+1),
		Peers: map[string]protocol.CorePeer{}, Quality: map[string]full.Reading{}}
	active, idle := b.Node.Peers[0], b.Node.Peers[1]
	b.Node.Peers = nil
	for i := 0; i < labClients; i++ {
		if i == w.index {
			continue
		}
		peer := labNode(i)
		link := idle
		if i >= labWriters && i < labWriters+10 {
			link = active
			paths := map[protocol.PathType]protocol.PathCounters{}
			for _, p := range protocol.CorePaths() {
				paths[p] = protocol.PathCounters{}
			}
			paths[protocol.PathTypeDirectIPv4] = protocol.PathCounters{TxBytes: uint64(seq * 700), RxBytes: uint64(seq * 42), TxPackets: uint64(seq * 3), RxPackets: uint64(seq)}
			f.Peers[peer] = protocol.CorePeer{Generation: 1, Selected: protocol.PathTypeDirectIPv4, Paths: paths}
			f.Quality[peer] = full.Reading{Received: uint64(seq * 99), Missing: uint64(seq), Pongs: uint64(seq * 3), Path: protocol.PathTypeDirectIPv4, RTTUS: []uint32{12000, 17000, 13000}}
		}
		link.PeerNodeID, link.PeerTailnetIPs = peer, []string{labAddress(i)}
		b.Node.Peers = append(b.Node.Peers, link)
	}
	if err := w.cursor.Attach(b, f); err != nil {
		return nil, err
	}
	if !ingest.ValidBatchForChannel(b, ns.Channel) {
		return nil, fmt.Errorf("invalid full fixture writer %d batch %d", w.index, seq)
	}
	return b, nil
}

func (w *labWriter) submit(ctx context.Context, s *Store, start time.Time, seq int) error {
	b, err := w.batch(start, seq)
	if err != nil {
		return err
	}
	began := time.Now()
	ack, err := s.Ingest(ctx, b)
	if err != nil {
		return err
	}
	if ack.AckedThroughSeq != b.IdempotencyKey.Sequence {
		return fmt.Errorf("wrong receipt")
	}
	if seq > labWarmup {
		w.samples = append(w.samples, time.Since(began))
	}
	return nil
}

func validateLabContent(t *testing.T, s *Store, writers []*labWriter, want int) int {
	t.Helper()
	ctx := t.Context()
	var receipts, frames, inconsistent int
	if err := s.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM batches),(SELECT count(*) FROM link_frames),
       (SELECT count(*) FROM agents a WHERE NOT EXISTS(SELECT 1 FROM link_frames f WHERE f.agent_id=a.agent_id AND f.session_id=a.session_id AND f.sequence=a.last_sequence)
       OR a.last_sequence<>(SELECT count(*) FROM batches b WHERE b.agent_id=a.agent_id))`).Scan(&receipts, &frames, &inconsistent); err != nil || inconsistent != 0 || frames != receipts || frames < labWarmup*labWriters || frames > labWriters*labSamples || want != 0 && frames != want {
		t.Fatal("incomplete image", frames, receipts, inconsistent, err)
	}
	agents, err := s.Nodes(ctx, testNS.TailnetID)
	if err != nil || len(agents) != labWriters {
		t.Fatal("missing collectors", err)
	}
	for _, w := range writers {
		i := slices.IndexFunc(agents, func(n Node) bool { return n.AgentID == w.owner.AgentID })
		if i < 0 || agents[i].Snapshot == nil || len(agents[i].Snapshot.Peers) != labClients-1 {
			t.Fatal("incomplete peer map")
		}
		last := agents[i].Snapshot.LatestDiagnostic.CapturedAt
		q, err := s.RecentQuality(ctx, w.owner.Namespace, w.owner.AgentID, last, last.Add(time.Second))
		if err != nil || len(q) != 10 {
			t.Fatal("missing active directions", len(q), err)
		}
		for _, item := range q {
			v, p := item.Traffic, item.Passive
			if v == nil || v.TxBytes != 700 || v.RxBytes != 42 || v.TxPackets != 3 || v.RxPackets != 1 ||
				p == nil || p.Missing != 1 || p.Positions != 100 || len(p.Paths) != 1 || p.Paths[0].P50 != 13 || p.Paths[0].Jitter == nil || *p.Paths[0].Jitter != 4.5 {
				t.Fatal("inconsistent counter interval or passive sample")
			}
		}
	}
	return frames
}

// A short compressed-time database load, never an overnight network soak.
// Scope excludes HTTP, tsnet, browser, live VPN and service process RSS.
func TestReceiverStorageLoad(t *testing.T) {
	for _, backup := range []bool{false, true} {
		t.Run(fmt.Sprintf("backup-%t", backup), func(t *testing.T) {
			ctx := t.Context()
			start := time.Now().UTC().Truncate(time.Second).Add(-16 * time.Minute)
			dir := t.TempDir()
			src, image, copyPath := filepath.Join(dir, "monitor"), filepath.Join(dir, "image"), filepath.Join(dir, "copy")
			s := mustOpen(t, src)
			var writers []*labWriter
			for i := 0; i < labWriters; i++ {
				w := labCollector(i)
				writers = append(writers, w)
				if err := s.Register(ctx, w.owner.AgentID, w.owner.Namespace.InstanceID, protocol.TailnetBinding{
					NodeID: labNode(i), TailnetID: testNS.TailnetID, ControlURL: "https://controlplane.tailscale.com",
				}); err != nil {
					t.Fatal(err)
				}
				for seq := 1; seq <= labWarmup; seq++ {
					if err := w.submit(ctx, s, start, seq); err != nil {
						t.Fatal(err)
					}
				}
			}
			var wg sync.WaitGroup
			var manifest HistoryManifest
			var duration time.Duration
			barrier := make(chan struct{})
			for _, w := range writers {
				wg.Go(func() {
					<-barrier
					for seq := labWarmup + 1; seq <= labSamples; seq++ {
						if err := w.submit(ctx, s, start, seq); err != nil {
							t.Error(err)
							return
						}
					}
				})
			}
			if backup {
				wg.Go(func() {
					<-barrier
					began := time.Now()
					var err error
					manifest, err = writers[0].owner.Backup(ctx, src, image)
					if err != nil {
						t.Error(err)
					}
					duration = time.Since(began)
				})
			}
			close(barrier)
			wg.Wait()
			if t.Failed() {
				return
			}
			var times []time.Duration
			for _, w := range writers {
				times = append(times, w.samples...)
			}
			slices.Sort(times)
			if len(times) != labWriters*(labSamples-labWarmup) {
				t.Fatal("missing timing samples")
			}
			p := func(n int) time.Duration { return times[(len(times)*n+99)/100-1].Round(time.Microsecond) }
			live := validateLabContent(t, s, writers, labWriters*labSamples)
			copied := 0
			if backup {
				if err := writers[0].owner.RestoreCopy(ctx, image, copyPath, manifest); err != nil {
					t.Fatal(err)
				}
				copied = validateLabContent(t, mustOpen(t, copyPath), writers, 0)
			}
			h := measured(t, s)
			t.Logf("go=%s procs=%d frames=%d timed=%d p50=%v p95=%v p99=%v db=%d wal=%d pending=%d copy_duration=%v copy_bytes=%d restored_frames=%d", runtime.Version(), runtime.GOMAXPROCS(0), live, len(times), p(50), p(95), p(99), h.DatabaseBytes, h.WALFileBytes, h.WALPendingBytes, duration.Round(time.Microsecond), manifest.Bytes, copied)
		})
	}
}
