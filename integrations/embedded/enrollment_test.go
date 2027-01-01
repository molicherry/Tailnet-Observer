package embedded

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/test/testutil"
)

type invitationFixture struct {
	host                       *testCore
	config                     Config
	id                         string
	access                     *storage.CollectorAccess
	claims, checks, uploads    atomic.Int32
	lost, malformed, wrongNode atomic.Bool
}

func newInvitation(t *testing.T) *invitationFixture {
	t.Helper()
	ctx := t.Context()
	ns := protocol.NamespaceBinding{LocalNodeID: "primary", ServerNodeID: "server", TailnetID: "network", InstanceID: "main", ServerURL: "http://100.64.0.1:8080", Channel: protocol.TransportModeSchemeATailnetHTTP}
	token, ticket, err := ingest.IssueInvitation(ns, "100.64.0.1", "phone")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { token.Clear(); ticket.Bearer.Clear() })
	f := &invitationFixture{host: &testCore{pin: "100.64.0.1"}, config: Config{Server: ns.ServerURL, ServerNodeID: ns.ServerNodeID, Self: "phone", StateDir: testutil.TempDir(t), BootstrapToken: token}}
	cfg := server.PrivateConfig{Namespace: ns, AgentID: "main", ReaderNodeID: "reader", AgentDigest: sha256.Sum256([]byte("test-writer")), ReaderDigest: sha256.Sum256([]byte("test-reader")), WhoIs: func(context.Context, string) (string, error) {
		if f.wrongNode.Load() {
			return "other", nil
		}
		return "phone", nil
	}}
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "metrics.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	f.access, err = storage.OpenCollectorAccess(ctx, filepath.Join(t.TempDir(), "grants.sqlite"), server.WebScope(cfg))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.access.Close(); err != nil {
			t.Error(err)
		}
	})
	cfg.Collectors = f.access
	f.id, err = f.access.InviteEmbedded(ctx, ns, "phone", sha256.Sum256([]byte(ticket.Bearer.Value())), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	h, err := server.NewPrivateHandler(db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "100.64.0.2:7777"
		auth := r.Header.Get("Authorization")
		if strings.Contains(auth, token.Value()) {
			t.Error("raw subscription credential transmitted")
		}
		if r.URL.Path == "/api/v1/collectors/embedded/verify" {
			if auth != "" {
				t.Error("proof leaked credentials")
			}
			h.ServeHTTP(w, r)
			return
		}
		claim := r.URL.Path == "/api/v1/collectors/embedded/bootstrap"
		if auth == "" || (auth == "Bearer "+ticket.Bearer.Value()) != claim {
			t.Error("wrong credential role")
		}
		switch {
		case claim:
			f.claims.Add(1)
			files, err := os.ReadDir(filepath.Join(f.config.StateDir, "observer-private"))
			if err != nil || len(files) != 1 || files[0].Name() != f.id+".credential" {
				t.Error("machine not durable before claim")
			}
		case r.URL.Path == "/api/v1/collectors/embedded/bootstrap-state":
			f.checks.Add(1)
		case r.URL.Path == "/api/v1/telemetry/batch":
			f.uploads.Add(1)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if bytes.Contains(rec.Body.Bytes(), []byte(ticket.Bearer.Value())) || bytes.Contains(rec.Body.Bytes(), []byte(token.Value())) {
			t.Error("proof reflected")
		}
		if claim && f.lost.Swap(false) && rec.Code == http.StatusOK {
			panic(http.ErrAbortHandler) // committed, response not received
		}
		if !claim && f.malformed.Load() {
			if _, err := io.WriteString(w, "{\"state\":\"pending\",\"state\":\"missing\"}"); err != nil {
				t.Error(err)
			}
			return
		}
		w.WriteHeader(rec.Code)
		if _, err := w.Write(rec.Body.Bytes()); err != nil && !errors.Is(err, context.Canceled) && r.Context().Err() == nil {
			t.Error(err)
		}
	}))
	t.Cleanup(srv.Close)
	f.host.target = srv.Listener.Addr().String()
	return f
}

func TestInvitationLostReceiptRestartAndRevocation(t *testing.T) {
	f := newInvitation(t)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("receipt test dials=%d connected=%d timeouts=%d deadlines=%d errno=%d checks=%d claims=%d uploads=%d",
				f.host.dials.Load(), f.host.connected.Load(), f.host.timeouts.Load(), f.host.deadlines.Load(), f.host.lastErrno.Load(),
				f.checks.Load(), f.claims.Load(), f.uploads.Load())
		}
	})
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	f.lost.Store(true)
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		g, err := resolveGrant(run, f.config, f.host, 40*time.Millisecond)
		g.Bearer.Clear()
		done <- err
	}()
	for f.checks.Load() < 2 {
		select {
		case err := <-done:
			t.Fatalf("stopped before receipt recovery %v", err)
		case <-ctx.Done():
			t.Fatal("did not recover committed request")
		case <-time.After(20 * time.Millisecond):
		}
	}
	rows, err := f.access.List(ctx, time.Now(), true)
	if err != nil || len(rows) != 2 || rows[0].AgentID != "main" || rows[0].State != "active" ||
		rows[1].State != "pending" || f.uploads.Load() != 0 || f.claims.Load() != 1 {
		t.Fatal("pending state", err)
	}
	if _, err := resolveGrant(ctx, f.config, f.host, time.Second); !errors.Is(err, ingest.ErrEmbeddedBinding) {
		t.Fatal("two owners", err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal("cannot cancel approval", err)
	}
	if err := f.access.Decide(ctx, rows[1].AgentID, "approve", time.Now()); err != nil {
		t.Fatal(err)
	}
	check := func(c Config) {
		t.Helper()
		g, err := resolveGrant(ctx, c, f.host, time.Second)
		if err != nil || g.Agent != rows[1].AgentID || f.claims.Load() != 1 {
			t.Fatal("wrong identity after reload", err)
		}
		defer g.Bearer.Clear()
		if err := f.access.Check(ctx, g.Agent, g.Namespace.InstanceID, "phone", sha256.Sum256([]byte(g.Bearer.Value()))); err != nil {
			t.Fatal(err)
		}
	}
	check(f.config)
	ref := f.config
	ref.BootstrapToken.Clear()
	ref.TokenRef = f.id
	check(ref)
	run2, cancel2 := context.WithCancel(ctx)
	defer cancel2()
	go func() { done <- Run(run2, ref, f.host) }()
	for f.uploads.Load() == 0 {
		select {
		case err := <-done:
			t.Fatal("writer stopped", err)
		case <-ctx.Done():
			t.Fatal("no approved telemetry")
		case <-time.After(20 * time.Millisecond):
		}
	}
	cancel2()
	if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	lostFile := f.config
	lostFile.StateDir = testutil.TempDir(t)
	if _, err := resolveGrant(ctx, lostFile, f.host, time.Second); !errors.Is(err, ingest.ErrEmbeddedBinding) || f.claims.Load() != 1 {
		t.Fatal("spent ticket replayed after file loss", err)
	}
	if err := f.access.Decide(ctx, rows[1].AgentID, "revoke", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveGrant(ctx, ref, f.host, time.Second); !errors.Is(err, ingest.ErrEmbeddedBinding) || f.claims.Load() != 1 {
		t.Fatal("revoked identity resumed", err)
	}
}

func TestInvitationFailsClosedBeforeClaim(t *testing.T) {
	f := newInvitation(t)
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	reject := func(c Config, local bool) {
		t.Helper()
		dials := f.host.dials.Load()
		if _, err := resolveGrant(ctx, c, f.host, time.Second); !errors.Is(err, ingest.ErrEmbeddedBinding) || f.claims.Load() != 0 || local && f.host.dials.Load() != dials {
			t.Fatal("unexpected claim or network access", err)
		}
	}
	other := f.config
	other.TokenRef = f.id
	reject(other, true)
	other.BootstrapToken.Clear()
	reject(other, true)
	other.TokenRef = "../" + f.id
	reject(other, true)
	other = f.config
	other.ServerNodeID = "other"
	reject(other, true)
	f.host.badPeer.Store(true)
	reject(f.config, true)
	f.host.badPeer.Store(false)
	f.wrongNode.Store(true)
	reject(f.config, false)
	f.wrongNode.Store(false)
	f.malformed.Store(true)
	reject(f.config, false)
	f.malformed.Store(false)
	path := filepath.Join(f.config.StateDir, "observer-private", f.id+".credential")
	raw, err := os.ReadFile(path)
	defer clear(raw)
	if err != nil || bytes.Contains(raw, []byte(f.config.BootstrapToken.Value())) || runtime.GOOS == "windows" && bytes.Contains(raw, []byte("obs_agent_")) {
		t.Fatal("credential exposed or missing")
	}
	ref := f.config
	ref.BootstrapToken.Clear()
	ref.TokenRef = f.id
	for _, alter := range []func(*Config){
		func(c *Config) { c.Self = "other" }, func(c *Config) { c.Server = "https://other.example.com" },
		func(c *Config) { c.ServerTailnetIP = "100.64.0.5" }, func(c *Config) { c.PublicFallbackURL = "https://backup.example.com" },
	} {
		changed := ref
		alter(&changed)
		reject(changed, true)
	}
	damaged := []byte("truncated")
	if err := os.WriteFile(path, damaged, 0600); err != nil {
		t.Fatal(err)
	}
	reject(f.config, true)
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(damaged, after) {
		t.Fatal("damaged credential overwritten")
	}
}
