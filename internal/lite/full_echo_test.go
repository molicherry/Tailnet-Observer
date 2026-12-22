package lite

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestFullEchoRequiresConsentAndExplicitSend(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		err        error
		sent       int
	}{
		{"received", ingest.ProbeReceived, nil, 1},
		{"os timeout", ingest.ProbeTimeout, ErrEchoTimeout, 1},
		{"local deadline", ingest.ProbeUnavailable, context.DeadlineExceeded, 0},
		{"unavailable", ingest.ProbeUnavailable, errors.New("not sent"), 0},
		{"cancel", ingest.ProbeCanceled, context.Canceled, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, f := coreFixture(t, true)
			ctx := t.Context()
			defer c.Token.Clear()
			var calls atomic.Int32
			c.Diagnostics = &EmbeddedDiagnostics{Ledger: filepath.Join(t.TempDir(), "ledger.sqlite"), DERPAfter: time.Minute,
				Ping: func(_ context.Context, id string) (protocol.PathType, time.Duration, error) {
					if id != "other" {
						t.Error("wrong target")
					}
					calls.Add(1)
					return protocol.PathTypeUnknown, 10 * time.Millisecond, tc.err
				}}
			if c.valid() {
				t.Fatal("implicit active measurement")
			}
			c.Diagnostics.FullEcho = true
			preview := make(chan EchoSample, 1)
			c.Diagnostics.EchoSamples = preview
			for _, bad := range [][]string{nil, {c.Namespace.ServerNodeID}, {c.Namespace.LocalNodeID}, {"other", "extra"}} {
				c.Diagnostics.Focus = bad
				if c.valid() {
					t.Fatal("unsafe focus list accepted")
				}
			}
			c.Diagnostics.Focus = []string{"other"}
			if !c.valid() {
				t.Fatal("focus rejected")
			}
			d := openTestDiagnostics(t, c, protocol.RealClock{})
			q := testOutbox(t, c)
			s := newSampler()
			s.start = s.start.Add(-time.Minute)
			s.probes = d
			sample := func() *protocol.TelemetryBatch {
				if err := s.sample(ctx, q, &c); err != nil {
					t.Fatal(err)
				}
				row, b, err := q.first(ctx, time.Now())
				if err != nil || b == nil || !ingest.ValidBatch(b) {
					t.Fatal("invalid Full probe batch", err)
				}
				if err := q.acknowledge(ctx, row); err != nil {
					t.Fatal(err)
				}
				b.SentAt = time.Now().UTC()
				return b
			}
			base := sample()
			yes := true
			base.Node.Peers[0].Presence.Online = &yes
			d.observe(ctx, base, time.Now())
			d.workers.Wait()
			if calls.Load() != 0 {
				t.Fatal("probe before receipt")
			}
			d.delivered(deliveryResult{private: true})
			d.observe(ctx, base, time.Now())
			d.workers.Wait()
			d.observe(ctx, base, time.Now())
			d.workers.Wait()
			if calls.Load() != 1 || len(preview) != 0 {
				t.Fatalf("wrong attempt count %d", calls.Load())
			}
			b := sample()
			if len(b.Events) != 1 || b.Events[0].Attributes["outcome"] != tc.want || b.Events[0].Attributes["method"] != "icmp" || b.Events[0].CounterSourceID != f.Source {
				t.Fatal("invalid probe projection", len(b.Events))
			}
			e := &b.Events[0]
			select {
			case got := <-preview:
				if got.Outcome != tc.want || !got.At.Equal(e.ObservedAt) ||
					tc.want == ingest.ProbeReceived && got.RTT != 10*time.Millisecond ||
					tc.want != ingest.ProbeReceived && got.RTT != 0 {
					t.Fatal("local result disagreed with the accepted projection")
				}
			default:
				t.Fatal("missing local result")
			}
			for key, val := range map[string]string{"method": "disco", "path": string(protocol.PathTypeDERP), "attempt": "2"} {
				old := e.Attributes[key]
				e.Attributes[key] = val
				if ingest.ValidBatch(b) {
					t.Fatal("unsafe Full measurement was accepted", key)
				}
				e.Attributes[key] = old
			}
			db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "data.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if e := db.Close(); e != nil {
					t.Error(e)
				}
			}()
			if err := db.Register(ctx, c.AgentID, c.Namespace.InstanceID, base.Node.Binding); err != nil {
				t.Fatal(err)
			}
			// Use the original observed presence for the persisted baseline.
			base.Node.Peers[0].Presence.Online = nil
			if _, err := db.Ingest(ctx, base); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Ingest(ctx, b); err != nil {
				t.Fatal(err)
			}
			report, err := db.LinkHistory(ctx, c.Namespace, c.AgentID, "other", time.Now().UTC().Add(time.Millisecond))
			if err != nil || report.ProbeStats == nil || report.ProbeStats.Sent != tc.sent || (report.ProbeStats.LossPercent == nil) != (tc.sent == 0) {
				t.Fatalf("wrong aggregate %+v %v", report.ProbeStats, err)
			}
		})
	}
}

func TestEchoPreviewIsOptionalAndLocal(t *testing.T) {
	c, f := coreFixture(t, true)
	defer c.Token.Clear()
	preview := make(chan EchoSample, 1)
	c.Diagnostics = &EmbeddedDiagnostics{
		FullEcho: true, EchoSamples: preview, Focus: []string{"other"},
		Ledger: filepath.Join(t.TempDir(), "ledger.sqlite"), DERPAfter: time.Minute,
		Ping: func(context.Context, string) (protocol.PathType, time.Duration, error) {
			t.Fatal("preview must not trigger a probe")
			return protocol.PathTypeUnknown, 0, context.Canceled
		},
	}
	d := openTestDiagnostics(t, c, protocol.RealClock{})
	n := time.Now().UTC()
	r := probeReading{probeTarget: probeTarget{id: "other", source: f.Source, reason: ingest.ProbeReasonFocus, generation: 1},
		at: n, path: protocol.PathTypeUnknown, outcome: ingest.ProbeTimeout, attempt: 1, used: 1}
	d.config.FullEcho = false
	d.previewEcho(r)
	d.config.FullEcho = true
	d.config.Focus = []string{"elsewhere"}
	d.previewEcho(r)
	if len(preview) != 0 {
		t.Fatal("unrelated sample disclosed")
	}
	d.config.Focus = []string{"other"}
	d.tracks = map[string]linkObservation{"other": {source: f.Source, generation: 1}}
	s, q := newSampler(), testOutbox(t, c)
	s.start = s.start.Add(-time.Minute)
	node, err := c.Collect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	captured := time.Now()
	b := s.batch(q, node, captured)
	b.Node.LatestDiagnostic.OfflineCacheStatus = protocol.OfflineCacheEmpty
	if err := s.core.AttachAt(b, *f, captured); err != nil {
		t.Fatal(err)
	}
	b.Node.Binding.NodeID = ""
	d.results <- r
	d.attach(b, captured)
	if len(preview) != 0 || len(b.Events) != 0 || d.tracks["other"].delay != nil {
		t.Fatal("rejected merge reached preview")
	}
	d.previewEcho(r)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 1000 {
			d.previewEcho(r)
		}
	}()
	select {
	case <-done:
		if len(preview) != 1 {
			t.Fatal("expected only the first sample")
		}
	case <-time.After(time.Second):
		t.Fatal("backlogged preview blocked collector")
	}
}
