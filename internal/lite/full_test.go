package lite

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func coreFixture(t *testing.T, withCounters bool) (ContinuousConfig, *full.Frame) {
	t.Helper()
	cfg, _ := continuousFixture(t)
	cfg.AgentID, cfg.Namespace = ingest.WriterIdentity(cfg.Namespace, "sender", sha256.Sum256([]byte(cfg.Token.Value())), withCounters)
	cfg.MatchCore = !withCounters
	cfg.Notify = func(string) {}
	cfg.Collect = func(context.Context) (protocol.NodeSnapshot, error) {
		return ParseStatus([]byte(`{"BackendState":"Running","Self":{"ID":"sender","OS":"linux","TailscaleIPs":["100.64.0.2"]},"Peer":{"a":{"ID":"other","Active":true,"CurAddr":"[2001:db8::1]:1234"}}}`), cfg.Namespace.TailnetID)
	}
	paths := make(map[protocol.PathType]protocol.PathCounters)
	for _, k := range protocol.CorePaths() {
		paths[k] = protocol.PathCounters{}
	}
	frame := &full.Frame{Source: "mc-" + strings.Repeat("a", 32), Self: "sender", Revision: ingest.FullRevision,
		Peers: map[string]protocol.CorePeer{"other": {Generation: 1, Selected: protocol.PathTypePeerRelay, Paths: paths}}}
	cfg.ReadCore = func(context.Context) (full.Frame, error) { return *frame, nil }
	return cfg, frame
}

func TestFullOutboxBoundSDKAndAcknowledgement(t *testing.T) {
	cfg, frame := coreFixture(t, true)
	defer cfg.Token.Clear()
	ctx := t.Context()
	if !cfg.valid() {
		t.Fatal("valid core config rejected")
	}
	q := testOutbox(t, cfg)
	s := newSampler()
	s.start = s.start.Add(-2 * time.Minute)
	if err := s.sample(ctx, q, &cfg); err != nil {
		t.Fatal(err)
	}
	id, first, err := q.first(ctx, time.Now())
	if err != nil || first == nil || first.Node.Core == nil || first.Node.AgentMode != protocol.AgentModeFull || len(first.Events) != 0 {
		t.Fatal("missing baseline", err)
	}
	if err := q.acknowledge(ctx, id); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	frame.Cursor = 2
	frame.Events = []full.Change{
		{Peer: "other", Sequence: 1, Previous: protocol.PathTypePeerRelay, Current: protocol.PathTypeDirectIPv6, At: now.Add(-time.Millisecond), AgeNS: int64(time.Millisecond)},
		{Peer: "other", Sequence: 2, Previous: protocol.PathTypeDirectIPv6, Current: protocol.PathTypePeerRelay, At: now},
	}
	if err := s.sample(ctx, q, &cfg); err != nil {
		t.Fatal(err)
	}
	id, b, err := q.first(ctx, time.Now())
	if err != nil || b == nil || len(b.Events) != 2 || b.IdempotencyKey.Sequence != 3 || b.Events[0].Event != protocol.EventPathRecovered {
		t.Fatal("missing events", err)
	}
	var registrations, attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+cfg.Token.Value() {
			t.Error("writer binding")
			w.WriteHeader(401)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/register") {
			registrations.Add(1)
			var reg protocol.Registration
			if json.NewDecoder(r.Body).Decode(&reg) != nil || reg.AgentID != cfg.AgentID || reg.TargetNamespaceKey != cfg.Namespace.Key() {
				t.Error("registration")
			}
			w.WriteHeader(204)
			return
		}
		gz, err := gzip.NewReader(r.Body)
		if err != nil || r.Header.Get("Content-Encoding") != "gzip" {
			t.Error("gzip expected")
			w.WriteHeader(400)
			return
		}
		got, err := protocol.DecodeBatchJSON(gz)
		if gz.Close() != nil || err != nil || !ingest.ValidBatchForChannel(got, cfg.Namespace.Channel) || got.PayloadSHA256 != b.PayloadSHA256 || got.SentAt.IsZero() ||
			len(got.Events) != 2 || got.Events[1].Sequence != 3 {
			t.Error("corrupted upload", err)
			w.WriteHeader(400)
			return
		}
		ack := protocol.BatchAck{SchemaVersion: got.SchemaVersion, BatchID: got.BatchID, IdempotencyKey: got.IdempotencyKey, AckedThroughSeq: got.IdempotencyKey.Sequence}
		if attempts.Add(1) == 1 {
			ack.AcceptedCount = 1
		} else {
			ack.DuplicateCount = 2
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(ack); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()
	dials := &testDialStats{dialer: loopDial(srv.Listener.Addr().String())}
	cfg.Policy.TailnetDialer = dials
	// A transport error before the first receipt must not satisfy the
	// partial-ACK assertion, even if the outbox correctly retains the row.
	firstAck, err := Report(ctx, cfg.Policy, cfg.Token, *b)
	if err == nil || err.Error() != "server did not confirm this collector batch" || firstAck.AckedThroughSeq != 0 ||
		registrations.Load() != 1 || attempts.Load() != 1 {
		t.Fatalf("partial ACK not verified: error=%T acked=%d registrations=%d uploads=%d failed_dials=%d errno=%d",
			err, firstAck.AckedThroughSeq, registrations.Load(), attempts.Load(), dials.failed.Load(), dials.lastErrno.Load())
	}
	id2, retry, err := q.first(ctx, time.Now())
	if err != nil || id2 != id || retry == nil || retry.PayloadSHA256 != b.PayloadSHA256 {
		t.Fatal("changed retry")
	}
	if ack, err := Report(ctx, cfg.Policy, cfg.Token, *retry); err != nil || ack.DuplicateCount != 2 ||
		registrations.Load() != 2 || attempts.Load() != 2 {
		t.Fatalf("retry not verified: error=%T duplicates=%d registrations=%d uploads=%d failed_dials=%d errno=%d",
			err, ack.DuplicateCount, registrations.Load(), attempts.Load(), dials.failed.Load(), dials.lastErrno.Load())
	}
	if err := q.acknowledge(ctx, id2); err != nil {
		t.Fatal(err)
	}
	if _, left, err := q.first(ctx, time.Now()); err != nil || left != nil {
		t.Fatal("queue not empty")
	}
}

// The Full sender clears fallback state on every success. A valid receipt
// should still complete exactly one exchange, even across uploader recreation.
func TestFullContinuousClockReceipt(t *testing.T) {
	cfg, _ := coreFixture(t, true)
	defer cfg.Token.Clear()
	q := testOutbox(t, cfg)
	s := newSampler()
	s.start = s.start.Add(-time.Minute)
	sender := newDelivery(s.session)
	defer sender.scrub()

	var registrations, attempts atomic.Int32
	headers := make(chan []string, 5)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/register") {
			if len(r.Header.Values(protocol.ClockReceiptHeader)) != 0 {
				t.Error("registration exposed a private clock receipt")
			}
			registrations.Add(1)
			w.WriteHeader(204)
			return
		}
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			t.Error("missing private batch")
			w.WriteHeader(400)
			return
		}
		got, err := protocol.DecodeBatchJSON(gz)
		if gz.Close() != nil || err != nil || got.ClockExchange == nil || !got.SentAt.Equal(got.ClockExchange.T1) {
			t.Error("invalid clock request")
			w.WriteHeader(400)
			return
		}
		headers <- r.Header.Values(protocol.ClockReceiptHeader)
		i := attempts.Add(1)
		if i != 2 {
			w.Header().Set(protocol.ServerVersionHeader, "25d")
		}
		now := time.Now().UTC()
		ack := protocol.BatchAck{SchemaVersion: got.SchemaVersion, BatchID: got.BatchID, IdempotencyKey: got.IdempotencyKey,
			AckedThroughSeq: got.IdempotencyKey.Sequence, AcceptedCount: len(got.Events),
			ClockExchange: &protocol.ClockExchangeWire{T1: got.SentAt, T2: now, T3: now}}
		if err := json.NewEncoder(w).Encode(ack); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()
	cfg.Policy.TailnetDialer = loopDial(srv.Listener.Addr().String())
	trackTestDials(t, &cfg)

	var previous uint64
	for i := 1; i <= 5; i++ {
		run := s
		if i == 4 {
			// Simulate replay of a durable batch captured by another process.
			run = newSampler()
			run.start = run.start.Add(-time.Minute)
		}
		b, _, err := run.capture(t.Context(), q, &cfg)
		if err != nil || b == nil {
			t.Fatal("capture", i, err)
		}
		result := sender.deliver(t.Context(), &cfg, *b, uploadSnapshot)
		if result.err != nil || !result.private || int(attempts.Load()) != i || int(registrations.Load()) != i {
			t.Fatalf("private round %d: error=%T private=%t uploads=%d registrations=%d", i,
				result.err, result.private, attempts.Load(), registrations.Load())
		}
		values := <-headers
		if i == 2 {
			if got := protocol.ReportedClockReceipt(values); got == nil || got.Sequence != previous || got.T4.Before(got.T1) {
				t.Fatal("second private batch lost its predecessor")
			}
		} else if len(values) != 0 {
			t.Fatal("unexpected clock receipt after restart, old server or replay", i)
		}
		if (sender.previous != nil) != (i != 2 && i != 4) {
			t.Fatal("unexpected saved receipt", i)
		}
		previous = b.IdempotencyKey.Sequence
	}
}

func TestSameCoreLiteAndDaemonRestart(t *testing.T) {
	for _, fullMode := range []bool{false, true} {
		cfg, frame := coreFixture(t, fullMode)
		defer cfg.Token.Clear()
		unsafe := cfg
		unsafe.FallbackHost = "upload.example.com"
		if unsafe.valid() {
			t.Fatal("public transport enabled")
		}
		unsafe = cfg
		unsafe.MatchCore = fullMode
		if unsafe.valid() {
			t.Fatal("wrong mode")
		}
		if !cfg.valid() {
			t.Fatal("wrong validation")
		}
		read := cfg.ReadCore
		var n int
		cfg.ReadCore = func(ctx context.Context) (full.Frame, error) {
			n++
			copy := *frame
			if n == 2 {
				copy.Source = "mc-" + strings.Repeat("b", 32)
			}
			return copy, nil
		}
		ctx := t.Context()
		q, s := testOutbox(t, cfg), newSampler()
		if err := s.sample(ctx, q, &cfg); err != nil {
			t.Fatal(err)
		}
		if _, b, err := q.first(ctx, time.Now()); err != nil || b != nil {
			t.Fatal("mixed incarnations")
		}
		cfg.ReadCore = read
		if err := s.sample(ctx, q, &cfg); err != nil {
			t.Fatal(err)
		}
		_, b, err := q.first(ctx, time.Now())
		if err != nil || b == nil || b.Node.LatestDiagnostic.OfflineCacheStatus != protocol.OfflineCacheDegradedDropped {
			t.Fatal("restart gap missing", err)
		}
		if fullMode != (b.Node.Core != nil) || (!fullMode && (b.Node.CoreRef != frame.Source || b.Node.AgentMode != protocol.AgentModeLite || b.Node.Capabilities.CanReadPeerTraffic || len(b.Events) > 0)) {
			t.Fatal("wrong mode evidence")
		}
	}
}

func windowsFixture(t *testing.T) (ContinuousConfig, *full.Frame) {
	t.Helper()
	cfg, frame := coreFixture(t, true)
	collect := cfg.Collect
	cfg.Collect = func(ctx context.Context) (protocol.NodeSnapshot, error) {
		n, err := collect(ctx)
		n.OS = "windows"
		return n, err
	}
	return cfg, frame
}

func TestWindowsUpgradeKeepsExistingQueue(t *testing.T) {
	cfg, frame := windowsFixture(t)
	defer cfg.Token.Clear()
	ctx := t.Context()
	// Close the database between the old and new sampler processes.
	t.Run("previous", func(t *testing.T) {
		if err := newSampler().sample(ctx, testOutbox(t, cfg), &cfg); err != nil {
			t.Fatal(err)
		}
	})
	q := testOutbox(t, cfg)
	frame.Revision = ingest.WindowsFullRevision
	frame.Source = "mc-" + strings.Repeat("b", 32)
	if err := newSampler().sample(ctx, q, &cfg); err != nil {
		t.Fatal(err)
	}
	var prior int64
	for _, revision := range []string{ingest.FullRevision, ingest.WindowsFullRevision} {
		id, b, err := q.first(ctx, time.Now())
		if err != nil || id <= prior || b == nil || b.Node.UpstreamCommit != revision || !ingest.ValidBatch(b) || b.IdempotencyKey.AgentID != cfg.AgentID {
			t.Fatal("dropped, reordered or relabelled a queued batch", err)
		}
		if err := q.acknowledge(ctx, id); err != nil {
			t.Fatal(err)
		}
		prior = id
	}
	if _, b, err := q.first(ctx, time.Now()); err != nil || b != nil {
		t.Fatal("duplicate after upgrade", err)
	}
}

func TestWindowsUpgradeDuringSample(t *testing.T) {
	cfg, frame := windowsFixture(t)
	defer cfg.Token.Clear()
	var reads int
	cfg.ReadCore = func(context.Context) (full.Frame, error) {
		reads++
		copy := *frame
		if reads > 1 {
			copy.Revision = ingest.WindowsFullRevision
		}
		return copy, nil
	}
	ctx := t.Context()
	q, s := testOutbox(t, cfg), newSampler()
	if err := s.sample(ctx, q, &cfg); err != nil {
		t.Fatal(err)
	}
	if _, b, err := q.first(ctx, time.Now()); err != nil || b != nil || reads != 2 {
		t.Fatal("sample mixed two revisions", err)
	}
	if err := s.sample(ctx, q, &cfg); err != nil {
		t.Fatal(err)
	}
	_, b, err := q.first(ctx, time.Now())
	if err != nil || b == nil || !ingest.ValidBatch(b) || b.Node.UpstreamCommit != ingest.WindowsFullRevision || b.Node.LatestDiagnostic.OfflineCacheStatus != protocol.OfflineCacheDegradedDropped {
		t.Fatal("failed to report a clean Windows baseline and sampling gap", err)
	}
}
