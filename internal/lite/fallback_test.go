package lite

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

func grantServer(t *testing.T, cfg *ContinuousConfig, change func(*ingest.FallbackGrant)) *atomic.Int64 {
	t.Helper()
	var issued atomic.Int64
	host, agent, scope, secret := cfg.FallbackHost, cfg.AgentID, cfg.Namespace.Key(), cfg.Token.Value()
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/telemetry/fallback" || r.Header.Get("Authorization") != "Bearer "+secret {
			http.NotFound(w, r)
			return
		}
		var m map[string]string
		if json.NewDecoder(r.Body).Decode(&m) != nil || len(m) != 1 || m["host"] != host {
			http.Error(w, "rejected", 403)
			return
		}
		var key [32]byte
		rand.Read(key[:])
		g := ingest.FallbackGrant{Host: host, Agent: agent, Namespace: scope, Token: hex.EncodeToString(key[:])}
		if change != nil {
			change(&g)
		}
		issued.Add(1)
		if err := json.NewEncoder(w).Encode(g); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(h.Close)
	cfg.Policy.TailnetDialer = loopDial(h.Listener.Addr().String())
	return &issued
}

func TestLocalFallbackRequiresExactBoundApproval(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*ingest.FallbackGrant)
	}{
		{"host", func(g *ingest.FallbackGrant) { g.Host = "other.example.test" }},
		{"agent", func(g *ingest.FallbackGrant) { g.Agent = "other" }},
		{"namespace", func(g *ingest.FallbackGrant) { g.Namespace = "unrelated" }},
		{"zero", func(g *ingest.FallbackGrant) { g.Token = strings.Repeat("0", 64) }},
		{"encoding", func(g *ingest.FallbackGrant) { g.Token = strings.Repeat("X", 64) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := continuousFixture(t)
			c.FallbackHost = "upload.example.test"
			issued := grantServer(t, &c, tc.change)
			dials := &testDialStats{dialer: c.Policy.TailnetDialer}
			c.Policy.TailnetDialer = dials
			token, err := requestGrant(t.Context(), &c)
			if !errors.Is(err, errGrant) || token.IsSet() {
				t.Error("invalid grant not rejected")
			}
			if dials.attempts.Load() != 1 || dials.failed.Load() != 0 || issued.Load() != 1 {
				t.Errorf("invalid grant test did not complete one exchange (dials=%d failed=%d timeouts=%d issued=%d)",
					dials.attempts.Load(), dials.failed.Load(), dials.timeout.Load(), issued.Load())
			}
		})
	}
	c, _ := continuousFixture(t)
	for _, host := range []string{"https://upload.example.test", "invalid", "*", "100.64.0.5", "x.ts.net", "foo.example.test:443"} {
		c.FallbackHost = host
		if c.valid() {
			t.Fatal(host)
		}
	}
}

func TestFallbackLifecycleOnlyCurrentSamples(t *testing.T) {
	cfg, node := continuousFixture(t)
	cfg.FallbackHost = "upload.example.test"
	q := testOutbox(t, cfg)
	samples := newSampler()
	s := newDelivery(samples.session)
	now := time.Now().UTC()
	s.now = func() time.Time { return now }
	defer s.scrub()
	old := samples.batch(q, node, now.Add(-time.Second))
	ctx := t.Context()
	issued := grantServer(t, &cfg, nil)
	approved := func() {
		t.Helper()
		result := s.onPrivate(ctx, &cfg)
		if result.err != nil || !s.matches(&cfg) || s.token.Value() == cfg.Token.Value() {
			t.Fatal("missing private grant")
		}
	}
	approved()
	if issued.Load() != 1 {
		t.Fatal("wrong private handshake count")
	}
	approved()
	if issued.Load() != 1 {
		t.Fatal("unexpected reissue")
	}
	now = now.Add(time.Minute)
	b := samples.batch(q, node, now)
	previous := newSampler().batch(q, node, now)
	for _, changed := range []func(*ContinuousConfig){
		func(c *ContinuousConfig) { c.AgentID = "other" },
		func(c *ContinuousConfig) { c.FallbackHost = "other.example.test" },
		func(c *ContinuousConfig) { c.Namespace.InstanceID = "new" },
		func(c *ContinuousConfig) { c.Namespace.ServerNodeID = "new" },
	} {
		c := cfg
		changed(&c)
		if s.authorized(&c, *b, now) {
			t.Fatal("stale eligibility")
		}
	}
	for _, item := range []*protocol.TelemetryBatch{old, previous} {
		for range 4 {
			if s.afterFailure(ctx, &cfg, *item, sdk.ErrTailnetUnreachable).Channel != sdk.ChannelVerifiedTailnet {
				t.Fatal("historical queue reused")
			}
		}
	}
	for _, failure := range []error{context.DeadlineExceeded, errors.New("TLS verification"), sdk.ErrRedirectBlocked, sdk.ErrPeerVerificationFailed,
		errors.Join(sdk.ErrPeerVerificationFailed, sdk.ErrTailnetUnreachable), &sdk.UploadError{StatusCode: 401}, &sdk.UploadError{StatusCode: 403},
		&sdk.UploadError{StatusCode: 429}, &sdk.UploadError{StatusCode: 500}} {
		approved()
		for range 2 {
			s.afterFailure(ctx, &cfg, *b, sdk.ErrTailnetUnreachable)
		}
		if s.afterFailure(ctx, &cfg, *b, failure).Channel != sdk.ChannelVerifiedTailnet || s.token.IsSet() {
			t.Fatal("fallback on ambiguous failure")
		}
	}
	approved()
	for i := 1; i <= 3; i++ {
		d := s.afterFailure(ctx, &cfg, *b, sdk.ErrTailnetUnreachable)
		if (d.Channel == sdk.ChannelAuthorizedPublicFallback) != (i == 3) {
			t.Fatal("incorrect threshold")
		}
	}
	prior := s.token.Value()
	recovery := s.onPrivate(ctx, &cfg)
	if !strings.Contains(recovery.notice, "recovered") || s.controller.ActiveChannel() != sdk.ChannelVerifiedTailnet || prior == s.token.Value() {
		t.Fatal("recovery did not prioritize private")
	}
	now = now.Add(ingest.FallbackLifetime)
	if s.authorized(&cfg, *b, now) {
		t.Fatal("expired grant")
	}
}

func TestDisabledFallbackDoesNotNegotiate(t *testing.T) {
	cfg, _ := continuousFixture(t)
	count := grantServer(t, &cfg, nil)
	s := newDelivery("local")
	if r := s.onPrivate(t.Context(), &cfg); s.token.IsSet() || r.notice != "" || count.Load() != 0 {
		t.Fatal("unexpected public authorization")
	}
}
