//go:build windows && observer_windows_full && integration

package main

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	wc "github.com/molicherry/Tailnet-Observer/internal/wincollector"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Use the normal 30-second scheduler. No fake clock, public socket, VPN,
// registry, service installation or wall-clock changes. Four fresh ACKs are
// required to prove three contiguous intervals; a launch ACK alone is not one.
func TestBackgroundThreeIntervals(t *testing.T) {
	lab := collectorTestServerAt(t, t.TempDir(), nil, 125*time.Second)
	target, err := parseJoin([]string{"100.64.0.1", lab.cfg.Namespace.ServerNodeID, lab.cfg.Namespace.TailnetID})
	if err != nil {
		t.Fatal("test target")
	}
	target.full = true
	node := liveNode{id: "second", tailnet: target.ns.TailnetID, ip: netip.MustParseAddr("100.64.0.4")}
	grant := func() liteCredential {
		t.Helper()
		c, e := newWriter(target, node)
		if e != nil {
			t.Fatal("writer generation")
		}
		if state, e := requestCollector(lab.ctx, withProof(lab.base, c), c); e != nil || state != "pending" {
			t.Fatal("application")
		}
		return c
	}
	old := grant()
	decide := func(c liteCredential, cmd string) error {
		return lab.cfg.Collectors.Decide(lab.ctx, c.AgentID, cmd, time.Now())
	}
	if decide(old, "approve") != nil {
		t.Fatal("first approval")
	}
	current := grant()
	if current.AgentID == old.AgentID || !errors.Is(decide(current, "approve"), storage.ErrConflict) {
		t.Fatal("same node took a second Full approval")
	}
	if state, e := requestCollector(lab.ctx, withProof(lab.base, old), old); e != nil || state != "active" {
		t.Fatal("original approval affected")
	}
	if decide(old, "revoke") != nil || decide(current, "approve") != nil {
		t.Fatal("explicit handover")
	}
	root := filepath.Join(t.TempDir(), "background")
	if checkLiteDir(root, true) != nil || saveWriter(lab.ctx, root, current) != nil {
		t.Fatal("private writer storage")
	}
	instance := bootFixture{root: root, lab: lab, writer: current}
	run, stop := context.WithCancel(lab.ctx)
	defer stop()
	start := time.Now()
	var ack int64
	var observed receiptWindow
	var samples [4]time.Time
	var reports int32
	svc := wc.Supervisor{Run: instance.run, Publish: func(h wc.Health) error {
		if !h.Valid() || h.LastAck < ack || h.State == wc.Waiting || h.State == wc.Retrying || h.State == wc.Buffering {
			return wc.ErrSetup
		}
		if h.State == wc.Sending && h.LastAck > ack {
			ack = h.LastAck
			next, e := instance.window(run)
			if e != nil || !next.advances(observed) || !time.Now().Before(next.fresh) ||
				!time.Now().Before(next.reporting) || instance.receipts.Load() != reports+1 {
				return wc.ErrSetup
			}
			if reports >= int32(len(samples)) {
				return wc.ErrSetup
			}
			samples[reports] = next.sampled
			observed = next
			reports++
			if reports == 4 {
				stop()
			}
		}
		return nil
	}}
	if err := svc.Serve(run); !errors.Is(err, context.Canceled) || lab.ctx.Err() != nil || ack == 0 || instance.receipts.Load() != 4 || instance.sampled.Load() != 4 ||
		reports != 4 || time.Since(start) < 89*time.Second {
		t.Fatalf("fresh samples=%d receipts=%d status=%v", instance.sampled.Load(), instance.receipts.Load(), err)
	}
	records, err := instance.deliveries()
	if err != nil || len(records) != len(samples) {
		t.Fatal("the administrator cannot verify all four fresh samples")
	}
	for i, point := range records {
		if !point.SampledAt.Equal(samples[i]) || point.SampledAt.Before(start) || point.ReceivedAt.Before(point.SampledAt) ||
			i == 0 && point.Relation != "first" ||
			i != 0 && (point.Relation != "advanced" || !point.ReceivedAt.After(records[i-1].ReceivedAt)) {
			t.Fatalf("reader and administrator samples disagree at index %d", i)
		}
	}
	sel, err := readerSource(lab.ctx, lab.base, lab.reader, current.AgentID)
	if err != nil || !sel.full || sel.ns != current.Namespace {
		t.Fatal("incorrect source")
	}
	var r server.LinkHistory
	if !readPinnedJSON(lab.ctx, lab.base, lab.reader.Token, sel.prefix+"links/sender/history", http.StatusOK, &r) ||
		!expectedHistory(r, current.Namespace, "sender") || r.Samples != 4 || r.Excluded != 0 || r.Traffic == nil || !validTraffic(r, true) {
		t.Fatalf("committed history samples=%d excluded=%d", r.Samples, r.Excluded)
	}
	tr := r.Traffic
	if tr.Intervals != 3 || tr.CoveredMS < 89000 || tr.CoveredMS > 98000 || tr.Breaks != 0 || tr.Resets != 0 || tr.EventGaps != 0 {
		t.Fatalf("intervals=%d covered=%d", tr.Intervals, tr.CoveredMS)
	}
	direct := false
	for _, got := range tr.Paths {
		want := history.PathTotal{Path: got.Path}
		if got.Path == protocol.PathTypeDirectIPv4 {
			direct = true
			want.TxBytes, want.RxBytes, want.TxPackets, want.RxPackets = 660, 900, 6, 9
		}
		if got != want {
			t.Fatal("unexpected per-path counters")
		}
	}
	if !direct {
		t.Fatal("no observed direct path")
	}
	t.Logf("fresh=4 intervals=3 duration_ms=%d tx_bytes=660 rx_bytes=900 tx_packets=6 rx_packets=9", tr.CoveredMS)
}
