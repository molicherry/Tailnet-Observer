package lite

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

type unreachableTestDialer struct {
	calls atomic.Int32
	cause error
}

func (d *unreachableTestDialer) DialContext(_ context.Context, _ string, address string) (net.Conn, error) {
	if address != "100.64.0.1:8080" {
		return nil, sdk.ErrUntrustedTransport
	}
	d.calls.Add(1)
	if d.cause != nil {
		return nil, d.cause
	}
	return nil, sdk.ErrTailnetUnreachable
}

// Exercise the actual Report -> grant -> failed registration -> HTTPS batch ->
// recovery loop. The private adapter and the receiving applications are test
// doubles. The HTTPS peer uses the standard httptest certificate for example.com.
func TestDeliverySwitchAndPrivateRecovery(t *testing.T) {
	exerciseDeliverySwitch(t, false)
}

func TestEmbeddedDeliverySwitchAndPrivateRecovery(t *testing.T) {
	exerciseDeliverySwitch(t, true)
}

func exerciseDeliverySwitch(t *testing.T, embedded bool) {
	t.Helper()
	ctx := t.Context()
	cfg, _ := continuousFixture(t)
	var acquisitions atomic.Int32
	field := "host"
	if embedded {
		c, frame := coreFixture(t, true)
		cfg = c
		cfg.AgentID, cfg.Namespace = ingest.IdentityForMode(cfg.Namespace, "sender", sha256.Sum256([]byte(cfg.Token.Value())), protocol.AgentModeEmbedded)
		frame.Revision, frame.Dials = ingest.EmbeddedRevision, &full.DialCounts{Total: 1}
		field = "embedded_host"
		cfg.EmbeddedNetwork = func(context.Context) (sdk.Dialer, sdk.HostResolver, error) {
			acquisitions.Add(1)
			return loopDial(""), func(context.Context, string) ([]netip.Addr, error) { return nil, errors.New("test network only") }, nil
		}
	}
	cfg.FallbackHost = "example.com"
	if !cfg.valid() {
		t.Fatal("delivery configuration")
	}
	q := testOutbox(t, cfg)
	sampler := newSampler()
	sender := newDelivery(sampler.session)
	defer sender.scrub()
	var raw [32]byte
	rand.Read(raw[:])
	grant := ingest.FallbackGrant{Host: cfg.FallbackHost, Agent: cfg.AgentID, Namespace: cfg.Namespace.Key(), Token: hex.EncodeToString(raw[:])}
	batches := make(chan protocol.TelemetryBatch, 6)
	ack := func(w http.ResponseWriter, r *http.Request, transient bool) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/telemetry/batch" || r.Header.Get("Content-Encoding") != "gzip" {
			t.Error("unexpected telemetry route")
			w.WriteHeader(400)
			return
		}
		z, err := gzip.NewReader(r.Body)
		if err != nil {
			t.Error("invalid compressed payload")
			w.WriteHeader(400)
			return
		}
		var b protocol.TelemetryBatch
		err = json.NewDecoder(z).Decode(&b)
		if z.Close() != nil || err != nil || b.Validate() != nil {
			t.Error("invalid batch")
			w.WriteHeader(400)
			return
		}
		select {
		case batches <- b:
		default:
			t.Error("unexpected extra delivery")
			w.WriteHeader(400)
			return
		}
		if transient {
			w.Header().Set("Retry-After", "9")
			http.Error(w, "synthetic transient", 503)
			return
		}
		// Offer a valid exchange on both paths. Only a private ACK may
		// produce a hint for the next private upload.
		now := time.Now().UTC()
		w.Header().Set(protocol.ServerVersionHeader, "25d")
		if err := json.NewEncoder(w).Encode(protocol.BatchAck{SchemaVersion: b.SchemaVersion,
			ClockExchange: &protocol.ClockExchangeWire{T1: b.SentAt, T2: now, T3: now},
			BatchID:       b.BatchID, IdempotencyKey: b.IdempotencyKey, AckedThroughSeq: b.IdempotencyKey.Sequence}); err != nil {
			t.Error("ACK write failed")
		}
	}
	var registrations, grants, uploads atomic.Int32
	private := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+cfg.Token.Value() || r.Method != http.MethodPost {
			t.Error("wrong private authorization")
			w.WriteHeader(401)
			return
		}
		if r.URL.Path != "/api/v1/telemetry/batch" && len(r.Header.Values(protocol.QueueHealthHeader)) != 0 {
			t.Error("private non-batch request exposed queue counters")
		}
		if len(r.Header.Values(protocol.ClockReceiptHeader)) != 0 {
			t.Error("unexpected prior exchange on registration, fallback grant, first send or recovery")
		}
		switch r.URL.Path {
		case "/api/v1/agents/register":
			registrations.Add(1)
			w.WriteHeader(204)
		case "/api/v1/telemetry/batch":
			if r.Header.Get(protocol.QueueHealthHeader) != "1/2/5/7" {
				t.Error("private live telemetry lost structured queue counters")
			}
			ack(w, r, false)
		case "/api/v1/telemetry/fallback":
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 1 || body[field] != grant.Host {
				t.Error("wrong grant request")
			}
			grants.Add(1)
			if err := json.NewEncoder(w).Encode(grant); err != nil {
				t.Error("grant write failed")
			}
		default:
			t.Error("unexpected private endpoint")
			w.WriteHeader(404)
		}
	}))
	defer private.Close()
	edge := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.Header.Values(protocol.QueueHealthHeader)) != 0 {
			t.Error("public fallback exposed queue evidence")
		}
		if len(r.Header.Values(protocol.ClockReceiptHeader)) != 0 {
			t.Error("public fallback exposed a private clock receipt")
		}
		if r.TLS == nil || r.TLS.ServerName != grant.Host || r.Host != grant.Host ||
			r.Header.Get("Authorization") != "Bearer "+grant.Token || len(r.Cookies()) != 0 {
			t.Error("wrong HTTPS authority or credential")
			w.WriteHeader(401)
			return
		}
		ack(w, r, uploads.Add(1) == 1)
	}))
	defer edge.Close()
	// Confine all test traffic to the two loopback listeners. SDK transport
	// and destination policy are tested separately in pkg/sdk/public_test.go.
	tr := edge.Client().Transport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != grant.Host+":443" {
			return nil, sdk.ErrUntrustedTransport
		}
		return (&net.Dialer{}).DialContext(ctx, network, edge.Listener.Addr().String())
	}
	defer tr.CloseIdleConnections()
	send := func(ctx context.Context, public *sdk.VerifiedHTTPClient, token protocol.SecretString, b protocol.TelemetryBatch) (protocol.BatchAck, error) {
		if public.BaseURL.String() != "https://"+grant.Host || public.Channel != sdk.ChannelAuthorizedPublicFallback ||
			public.TransportMode != protocol.TransportModeTunnelPublicFallback || token.Value() != grant.Token {
			t.Fatal("unapproved channel")
		}
		public.HTTPClient.Transport = tr
		return uploadSnapshot(ctx, public, token, b)
	}
	checkReceived := func(want protocol.TelemetryBatch) {
		t.Helper()
		select {
		case got := <-batches:
			if got.BatchID != want.BatchID || got.IdempotencyKey != want.IdempotencyKey ||
				got.TargetNamespaceKey != want.TargetNamespaceKey || got.Node.LatestDiagnostic == nil ||
				!got.Node.LatestDiagnostic.CapturedAt.Equal(want.Node.LatestDiagnostic.CapturedAt) ||
				got.Node.LatestDiagnostic.TransportMode != cfg.Namespace.Channel {
				t.Fatal("retry changed identity, private binding or sample")
			}
		default:
			t.Fatal("missing delivery")
		}
	}
	queueSample := func() (int64, protocol.TelemetryBatch) {
		t.Helper()
		if err := sampler.sample(ctx, q, &cfg); err != nil {
			t.Fatal("could not queue a sample")
		}
		row, b, err := q.first(ctx, time.Now())
		if err != nil || b == nil || b.Node.LatestDiagnostic == nil {
			t.Fatal("missing queued sample")
		}
		return row, *b
	}
	confirm := func(row int64) {
		t.Helper()
		if err := q.acknowledge(ctx, row); err != nil {
			t.Fatal(err)
		}
		if _, b, err := q.first(ctx, time.Now()); err != nil || b != nil {
			t.Fatal("unexpected outstanding delivery")
		}
	}
	cfg.Notify = func(string) { t.Error("unexpected gap") }
	cfg.Policy.TailnetDialer = loopDial(private.Listener.Addr().String())
	id, first := queueSample()
	health := &protocol.QueueHealth{Pending: 2, Discarded: 5, SampleFailures: 7}
	sender.queue = health
	if r := sender.deliver(ctx, &cfg, first, send); r.err != nil || !sender.matches(&cfg) || grants.Load() != 1 {
		t.Fatalf("private delivery did not establish authorization (registration=%d grants=%d matched=%t failed=%t errno=%d)", registrations.Load(), grants.Load(), sender.matches(&cfg), r.err != nil, TransportErrnoForTest(r.err))
	}
	if sender.previous == nil {
		t.Fatal("no clock receipt after private authorization")
	}
	checkReceived(first)
	confirm(id)
	down := new(unreachableTestDialer)
	cfg.Policy.TailnetDialer = down
	id, next := queueSample()
	for i := 1; i <= 2; i++ {
		result := sender.deliver(ctx, &cfg, next, send)
		if sender.previous != nil {
			t.Fatal("old exchange survived an unsuccessful attempt")
		}
		if !errors.Is(result.err, sdk.ErrTailnetUnreachable) || result.notice != "" || uploads.Load() != 0 {
			t.Fatal("switched before threshold or lost transport classification", i)
		}
	}
	if acquisitions.Load() != 0 {
		t.Fatal("acquired a public route before threshold")
	}
	if embedded {
		if next.Node.AgentMode != protocol.AgentModeEmbedded || next.Node.Core == nil {
			t.Fatal("lost core record")
		}
		available := cfg.EmbeddedNetwork
		cfg.EmbeddedNetwork = func(context.Context) (sdk.Dialer, sdk.HostResolver, error) { return nil, nil, nil }
		missing := sender.deliver(ctx, &cfg, next, send)
		if !errors.Is(missing.err, errBackupDelivery) || uploads.Load() != 0 {
			t.Fatal("default dial when protection unavailable")
		}
		cfg.EmbeddedNetwork = available
		// Simulate a private ACK to reset the failure budget after the
		// unavailable host attempt. The original batch stays queued.
		sender.controller.RecordTailnetRecovered()
		down = new(unreachableTestDialer)
		cfg.Policy.TailnetDialer = down
		for range 2 {
			if d := sender.deliver(ctx, &cfg, next, send); !errors.Is(d.err, sdk.ErrTailnetUnreachable) {
				t.Fatalf("early fallback (failed=%t errno=%d)", d.err != nil, TransportErrnoForTest(d.err))
			}
		}
	}
	sender.queue = health
	result := sender.deliver(ctx, &cfg, next, send)
	if sender.queue != nil {
		t.Fatal("queue evidence persisted after a send attempt")
	}
	var delayed *sdk.UploadError
	if !errors.As(result.err, &delayed) || delayed.StatusCode != 503 || delayed.RetryAfter != 9*time.Second ||
		!strings.Contains(result.notice, "fallback selected") || strings.Contains(result.notice, grant.Token) {
		t.Fatal("public retry delay or switch notice missing")
	}
	checkReceived(next)
	if row, b, err := q.first(ctx, time.Now()); err != nil || row != id || b == nil || b.IdempotencyKey != next.IdempotencyKey {
		t.Fatal("public retry lost the pending batch")
	}
	if r := sender.deliver(ctx, &cfg, next, send); r.err != nil || r.notice != "" || down.calls.Load() != 4 || uploads.Load() != 2 {
		t.Fatal("public retry must try private first")
	}
	if sender.previous != nil {
		t.Fatal("public ACK created a private clock receipt")
	}
	checkReceived(next)
	confirm(id)
	cfg.Policy.TailnetDialer = loopDial(private.Listener.Addr().String())
	id, last := queueSample()
	sender.queue = health
	recovered := sender.deliver(ctx, &cfg, last, send)
	if recovered.err != nil || !strings.Contains(recovered.notice, "recovered") || registrations.Load() != 2 ||
		grants.Load() != 2 || uploads.Load() != 2 || sender.controller.ActiveChannel() != sdk.ChannelVerifiedTailnet {
		t.Fatalf("did not restore the private route (registrations=%d grants=%d uploads=%d failed=%t errno=%d)", registrations.Load(), grants.Load(), uploads.Load(), recovered.err != nil, TransportErrnoForTest(recovered.err))
	}
	if sender.previous == nil {
		t.Fatal("private clock receipts did not resume")
	}
	checkReceived(last)
	confirm(id)
	if embedded && acquisitions.Load() != 2 {
		t.Fatal("missing per-attempt host protection")
	}
}
