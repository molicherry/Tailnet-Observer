package lite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func pairedFixture(t *testing.T) (ContinuousConfig, chan EchoSample, chan string) {
	t.Helper()
	c, f := coreFixture(t, true)
	t.Cleanup(c.Token.Clear)
	f.Peers["another"] = f.Peers["other"]
	f.Peers["unselected"] = f.Peers["other"]
	c.Collect = func(context.Context) (protocol.NodeSnapshot, error) {
		return ParseStatus([]byte(`{"BackendState":"Running","Self":{"ID":"sender","OS":"linux","TailscaleIPs":["100.64.0.2"]},"Peer":{"a":{"ID":"another","Online":true},"b":{"ID":"other","Online":true},"c":{"ID":"unselected","Online":true}}}`), c.Namespace.TailnetID)
	}
	samples := make(chan EchoSample, 4)
	calls := make(chan string, 32)
	c.Diagnostics = &EmbeddedDiagnostics{FullEcho: true, PairedEcho: true, EchoSamples: samples, Focus: []string{"other", "another"},
		Ledger: filepath.Join(t.TempDir(), "pair.sqlite"), DERPAfter: time.Minute,
		Ping: func(ctx context.Context, id string) (protocol.PathType, time.Duration, error) {
			select {
			case calls <- id:
			case <-ctx.Done():
				return protocol.PathTypeUnknown, 0, ctx.Err()
			}
			switch id {
			case "other":
				return protocol.PathTypeUnknown, 15 * time.Millisecond, nil
			case "another":
				return protocol.PathTypeUnknown, 0, ErrEchoTimeout
			default:
				t.Error("unselected peer")
				return protocol.PathTypeUnknown, 0, context.Canceled
			}
		}}
	if !c.valid() {
		t.Fatal("valid explicit pair unavailable")
	}
	return c, samples, calls
}

func TestPairedEchoRequiresSeparateConsent(t *testing.T) {
	c, _, _ := pairedFixture(t)
	for _, ids := range [][]string{nil, {"other"}, {"other", "other"}, {"other", "another", "third"}, {c.Namespace.ServerNodeID, "another"}, {"other", c.Namespace.LocalNodeID}, {"other", "bad/"}} {
		c.Diagnostics.Focus = ids
		if c.valid() {
			t.Fatal("invalid pair accepted")
		}
	}
	c.Diagnostics.Focus = []string{"other", "another"}
	c.Diagnostics.PairedEcho = false
	if c.valid() {
		t.Fatal("implicit pair")
	}
	c.Diagnostics.PairedEcho = true
	c.Diagnostics.EchoSamples = nil
	if c.valid() {
		t.Fatal("unbound pair")
	}
}

func TestPairedEchoSharesBudgetAcrossReload(t *testing.T) {
	c, _, calls := pairedFixture(t)
	ctx := t.Context()
	clock := protocol.NewFakeClock(time.Now())
	d := openTestDiagnostics(t, c, clock)
	b := probeSnapshot(protocol.PathTypeDirectIPv4)
	other := b.Node.Peers[0]
	other.PeerNodeID = "another"
	b.Node.Peers = append([]protocol.PeerLinkSample{other}, b.Node.Peers...)
	b.Node.Core.Peers["another"] = b.Node.Core.Peers["other"]
	try := func(want string) {
		t.Helper()
		d.observe(ctx, &b, clock.Now())
		d.workers.Wait()
		if want == "" {
			if len(calls) != 0 {
				t.Fatal("unexpected request")
			}
			return
		}
		if len(calls) != 1 || <-calls != want || len(d.results) != 1 {
			t.Fatal("unexpected schedule", want)
		}
	}
	try("")
	d.delivered(deliveryResult{private: true})
	for i := 0; i < ingest.ProbeHourlyLimit/2; i++ {
		if i == 2 {
			d = openTestDiagnostics(t, c, clock)
		}
		d.delivered(deliveryResult{private: true})
		try("other")
		try("") // first preview still needs to be merged
		if r := <-d.results; r.used != i*2+1 || r.attempt != 1 {
			t.Fatal("first reservation")
		}
		try("another")
		if r := <-d.results; r.used != i*2+2 || r.attempt != 1 {
			t.Fatal("second reservation")
		}
		try("")
		clock.Advance(probeCooldown)
	}
	d = openTestDiagnostics(t, c, clock)
	d.delivered(deliveryResult{private: true})
	try("") // shared database survives restarts
	clock.Advance(time.Hour)
	try("") // stale private receipt
	d.delivered(deliveryResult{private: true})
	b.Node.Peers[1].Presence.Online = nil
	try("another")
	<-d.results
	d.delivered(deliveryResult{})
	b.Node.Peers[1].Presence.Online = b.Node.Peers[0].Presence.Online
	try("")
}

func TestPairedEchoIngestionByPeer(t *testing.T) {
	c, preview, calls := pairedFixture(t)
	ctx := t.Context()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "server.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	s, q := newSampler(), testOutbox(t, c)
	d := openTestDiagnostics(t, c, protocol.RealClock{})
	s.start = s.start.Add(-time.Minute)
	s.probes = d
	for i := 0; i < 4; i++ {
		if err := s.sample(ctx, q, &c); err != nil {
			t.Fatal(err)
		}
		d.workers.Wait()
		row, b, err := q.first(ctx, time.Now())
		if err != nil || b == nil || !ingest.ValidBatch(b) {
			t.Fatal("invalid or lost adaptive batch", i, err)
		}
		b.SentAt = time.Now().UTC()
		if i == 0 {
			if err := db.Register(ctx, c.AgentID, c.Namespace.InstanceID, b.Node.Binding); err != nil {
				t.Fatal(err)
			}
		}
		if len(calls) != min(i, 2) {
			t.Fatalf("unexpected send count on round %d: %d", i, len(calls))
		}
		if i < 2 {
			if len(b.Events) != 0 || len(preview) > 0 {
				t.Fatal("preview before verified merge")
			}
		} else {
			if len(b.Events) != 1 || len(preview) != 1 {
				t.Fatal("expected one accepted event and preview", i, len(b.Events), len(preview))
			}
			event := b.Events[0]
			got := <-preview
			want := []string{"other", "another"}[i-2]
			if event.TargetNodeID != want || got.Second != (i == 3) || got.Outcome != event.Attributes["outcome"] || !got.At.Equal(event.ObservedAt) {
				t.Fatal("wrong preview stream")
			}
		}
		if _, err := db.Ingest(ctx, b); err != nil {
			t.Fatal("server rejected a compatible batch", err)
		}
		if err := q.acknowledge(ctx, row); err != nil {
			t.Fatal(err)
		}
		d.delivered(deliveryResult{private: true})
	}
	if <-calls != "other" || <-calls != "another" {
		t.Fatal("unexpected pair order")
	}
	for _, peer := range []string{"other", "another", "unselected"} {
		end := time.Now().UTC().Add(time.Millisecond)
		report, err := db.LinkHistory(ctx, c.Namespace, c.AgentID, peer, end)
		if err != nil {
			t.Fatal(err)
		}
		p := report.ProbeStats
		if peer == "unselected" {
			if p != nil || len(report.Probes) != 0 {
				t.Fatal("unselected history received data")
			}
			continue
		}
		if p == nil || p.Sent != 1 || p.LossPercent == nil || len(report.Probes) != 1 || report.Probes[0].Peer != peer || p.Method != "icmp" {
			t.Fatal("incorrect direction", peer)
		}
		if peer == "other" && (*p.LossPercent != 0 || len(p.Paths) != 1 || p.Paths[0].P50 != 15 || p.Paths[0].Jitter != nil) {
			t.Fatal("reply contaminated by other peer")
		}
		if peer == "another" && (*p.LossPercent != 100 || len(p.Paths) != 0 || p.TimedOut != 1) {
			t.Fatal("timeout contaminated by other peer")
		}
	}
}
