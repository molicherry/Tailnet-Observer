//go:build windows || linux

package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"tailscale.com/net/memnet"
)

func testWriter(t *testing.T) liteCredential {
	t.Helper()
	target, err := parseJoin([]string{"100.64.0.1", "srv", "tn"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := newWriter(target, liveNode{id: "second", tailnet: "tn", ip: netip.MustParseAddr("100.64.0.4")})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCollectorJoinTarget(t *testing.T) {
	for _, args := range [][]string{nil, {"127.0.0.1", "srv", "net"}, {"100.64.0.1", "bad/id", "net"}, {"100.64.0.1", "srv", "net", "--http", "host"},
		{"100.64.0.1", "srv", "net", "--https", "bad.ts.net"}, {"fd7a:115c:a1e0::1", "srv", "net"}, {"100.64.0.1", "srv", "net", "extra"}} {
		if _, err := parseJoin(args); err == nil {
			t.Fatal("invalid join target")
		}
	}
	c, err := parseJoin([]string{"fd7a:115c:a1e0::1", "srv", "tn", "--https", "observer.example.test"})
	if err != nil || c.ns.Channel != protocol.TransportModeSchemeCPublicDomainHTTPS || c.ns.ServerURL != "https://observer.example.test:8080" {
		t.Fatal("scheme C not fixed")
	}
	if _, err := c.writer(liveNode{id: "second", tailnet: "changed", ip: netip.MustParseAddr("fd7a:115c:a1e0::2")}, rand.Text()); !errors.Is(err, errIdentity) {
		t.Fatal("cross-network writer")
	}
	w := testWriter(t)
	if !validWriter(w) || w.valid("reader") {
		t.Fatal("invalid roles")
	}
	for _, mutate := range []func(*liteCredential){
		func(c *liteCredential) { c.AgentID = "changed" },
		func(c *liteCredential) { c.Token = strings.Repeat("0", 64) },
		func(c *liteCredential) { c.Namespace.TailnetID = "other" },
		func(c *liteCredential) { c.Namespace.InstanceID = "other" },
		func(c *liteCredential) { c.Namespace.ServerNodeID = "other" },
		func(c *liteCredential) { c.Namespace.LocalNodeID = "other" },
		func(c *liteCredential) { c.Role = "reader" },
	} {
		bad := w
		mutate(&bad)
		if validWriter(bad) {
			t.Fatal("credential detached from identity")
		}
	}
}

func TestCollectorProfileIsolation(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "collector")
	if runtime.GOOS == "linux" && (os.Geteuid() == 0 || os.Geteuid() == 65534) {
		if checkLiteDir(dir, true) == nil {
			t.Fatal("privileged/shared account allowed")
		}
		return
	}
	if err := checkLiteDir(dir, true); err != nil {
		t.Fatal(err)
	}
	lock, err := lockLite(dir)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := lockLite(dir); err == nil || second != nil {
		t.Fatal("concurrent profile lock")
	}
	if exists, err := writerDirectory(dir); err != nil || exists {
		t.Fatal("unexpected profile")
	}
	c := testWriter(t)
	if err := saveWriter(ctx, dir, c); err != nil {
		t.Fatal(err)
	}
	if err := saveWriter(ctx, dir, testWriter(t)); err == nil {
		t.Fatal("overwritten")
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if saved, err := loadWriter(ctx, dir); err != nil || saved != c {
		t.Fatal("writer readback")
	}
	if _, err := os.Stat(filepath.Join(dir, "profile.dpapi")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("reader profile exists")
	}
	if done, err := additionalLite(ctx, dir, "lite-check", false); !done || err != nil {
		t.Fatal("offline check failed")
	}
	if done, err := additionalLite(ctx, dir, "lite-status", false); !done || err == nil {
		t.Fatal("writer allowed to read")
	}
	if runtime.GOOS == "windows" {
		raw, err := os.ReadFile(filepath.Join(dir, writerFile))
		if err != nil || strings.Contains(string(raw), c.Token) {
			t.Fatal("unsealed Windows profile")
		}
		if data, err := protectWriter(raw, dir+"-moved", false); err == nil || len(data) != 0 {
			t.Fatal("profile accepted outside directory")
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "profile.dpapi"), []byte("legacy"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := writerDirectory(dir); err == nil {
		t.Fatal("mixed identities allowed")
	}
	orphan := t.TempDir()
	if err := os.WriteFile(filepath.Join(orphan, "pending.sqlite"), []byte("queue"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := writerDirectory(orphan); err == nil {
		t.Fatal("orphaned queue reused")
	}
}

func TestCollectorLegacyIdentityRequiresServerProof(t *testing.T) {
	policy, pin, client := pinnedFixture(t)
	client.self.CurrentTailnet.StableID = ""
	if _, err := liveIdentity(client.self, false); err == nil {
		t.Fatal("paired path lost its stable ID requirement")
	}
	if err := policy.VerifyTailnetPeer(t.Context(), pin.target.Addr(), pin.wantID); err == nil {
		t.Fatal("legacy reader allowed")
	}
	pin.requireServerProof = true
	if _, err := boundIdentity(client.self, false, "tn"); err != nil {
		t.Fatal(err)
	}
	if err := pin.verify(t.Context(), pin.target.Addr(), pin.wantID); err != nil {
		t.Fatal(err)
	}
	client.self.CurrentTailnet.StableID = "different"
	if err := pin.verify(t.Context(), pin.target.Addr(), pin.wantID); err == nil {
		t.Fatal("explicitly conflicting Tailnet accepted")
	}
	client.self.CurrentTailnet.StableID = ""
	client.peer.Node.StableTailnetID = "different"
	if err := pin.verify(t.Context(), pin.target.Addr(), pin.wantID); err == nil {
		t.Fatal("explicitly conflicting destination accepted")
	}
	client.peer.Node.StableTailnetID = ""
	client.peer.Node.Sharer = 42
	if err := pin.verify(t.Context(), pin.target.Addr(), pin.wantID); err == nil {
		t.Fatal("shared peer accepted")
	}
}

func TestCollectorJoinAndPinnedReadback(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	_, s := fixture()
	ns := s.Namespace
	reader := liteCredential{Namespace: ns, AgentID: s.AgentID, Token: rand.Text(), Role: "reader"}
	cfg := server.PrivateConfig{Namespace: ns, AgentID: s.AgentID, AgentDigest: sha256.Sum256([]byte(rand.Text())),
		ReaderDigest: sha256.Sum256([]byte(reader.Token)), ReaderNodeID: ns.LocalNodeID, ServerIP: "100.64.0.1",
		WhoIs: func(_ context.Context, remote string) (string, error) {
			switch remote {
			case "100.64.0.4:3333":
				return "second", nil
			case "100.64.0.2:3333":
				return ns.LocalNodeID, nil
			}
			return "", errIdentity
		}}
	dir := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(dir, "private.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	cfg.Collectors, err = storage.OpenCollectorAccess(ctx, filepath.Join(dir, "collectors.sqlite"), server.WebScope(cfg))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := cfg.Collectors.Close(); err != nil {
			t.Error(err)
		}
	})
	h, err := server.NewPrivateHandler(db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var lies atomic.Bool
	var offline atomic.Bool
	var auth, proof atomic.Int32
	mem := new(inMemoryDialer)
	listener := memnet.Listen("100.64.0.1:8080")
	mem.current.Store(listener)
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.RemoteAddr = "100.64.0.4:3333"
			if r.Method == http.MethodGet {
				r.RemoteAddr = "100.64.0.2:3333"
			}
			if r.Header.Get("Authorization") != "" {
				auth.Add(1)
			}
			if strings.HasSuffix(r.URL.Path, "/verify") {
				proof.Add(1)
				if r.Header.Get("Authorization") != "" {
					t.Error("credential in proof")
				}
				if offline.Load() {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				if lies.Load() {
					w.Header().Set("Content-Type", "application/json")
					if _, err := w.Write([]byte(`{"proof":"wrong"}`)); err != nil {
						t.Error(err)
					}
					return
				}
			}
			h.ServeHTTP(w, r)
		}))
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	base := sdk.DialPolicyConfig{ServerBaseURL: ns.ServerURL, ExpectedServerNodeID: ns.ServerNodeID, TransportMode: ns.Channel, ServerTailnetIP: "100.64.0.1", AllowTailnetHTTP: true, TailnetDialer: mem,
		VerifyTailnetPeer: func(context.Context, netip.Addr, string) error { return nil }}
	c := testWriter(t)
	policy := withProof(base, c)
	lies.Store(true)
	if _, err := requestCollector(ctx, policy, c); err == nil || auth.Load() != 0 || proof.Load() != 1 {
		t.Fatal("credential crossed failed proof")
	}
	lies.Store(false)
	state, err := requestCollector(ctx, policy, c)
	if err != nil || state != "pending" || auth.Load() != 1 {
		t.Fatalf("enroll: %v %v", state, err)
	}
	if err := cfg.Collectors.Decide(ctx, c.AgentID, "approve", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := awaitWriter(ctx, policy, c, false); err != nil {
		t.Fatal(err)
	}
	node, err := lite.ParseStatus([]byte(`{"BackendState":"Running","Self":{"ID":"second","TailscaleIPs":["100.64.0.4"]},"Peer":{"a":{"ID":"sender","Active":true,"CurAddr":"192.0.2.1:1234"}}}`), "tn")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	node.LatestDiagnostic = &protocol.DiagnosticSnapshot{NodeID: "second", SnapshotID: "once", BootID: "boot", CapturedAt: now, TransportMode: ns.Channel,
		Reporting: node.Reporting, Lifecycle: node.Lifecycle, Capabilities: node.Capabilities, OfflineCacheStatus: protocol.OfflineCacheEmpty}
	batch := protocol.TelemetryBatch{SchemaVersion: 1, BatchID: "once", BootID: "boot", Node: node, SentAt: now, TargetNamespaceKey: c.Namespace.Key(),
		IdempotencyKey: protocol.IdempotencyKey{AgentID: c.AgentID, InstanceID: c.Namespace.InstanceID, SessionID: "test", Sequence: 1}}
	token := protocol.NewSecretString(c.Token)
	defer token.Clear()
	if _, err := lite.Report(ctx, policy, token, batch); err != nil {
		t.Fatal(err)
	}
	for _, list := range []bool{false, true} {
		var report strings.Builder
		if err := showCollectors(ctx, base, reader, list, &report); err != nil || !strings.Contains(report.String(), "Approved 2, registered 1, reporting 1, fresh 1") ||
			strings.Contains(report.String(), c.AgentID) != list || strings.Contains(report.String(), c.Token) {
			t.Fatalf("bad summary: %v", err)
		}
	}
	sel, err := readerSource(ctx, base, reader, c.AgentID)
	if err != nil || sel.ns != c.Namespace {
		t.Fatal("unbound reader source")
	}
	var output strings.Builder
	if err := selectedLinks(ctx, base, reader, sel, true, &output); err != nil || !strings.Contains(output.String(), "second -> sender") {
		t.Fatal("selected link missing", err)
	}
	if err := selectedHistory(ctx, base, reader, sel, "sender"); err != nil {
		t.Fatal(err)
	}
	t.Run("independent Linux Full enrollment and readback", func(t *testing.T) {
		target, err := parseJoin([]string{"100.64.0.1", ns.ServerNodeID, ns.TailnetID})
		if err != nil {
			t.Fatal(err)
		}
		target.full = true
		fc, err := newWriter(target, liveNode{id: "second", tailnet: ns.TailnetID, ip: c.LocalIP})
		if err != nil || !validWriter(fc) || !ingest.FullCollector(fc.AgentID) {
			t.Fatal("Full writer", err)
		}
		fullPolicy := withProof(base, fc)
		before := auth.Load()
		lies.Store(true)
		if _, err := requestCollector(ctx, fullPolicy, fc); err == nil || auth.Load() != before {
			t.Fatal("Full proof bypassed")
		}
		lies.Store(false)
		if state, err := requestCollector(ctx, fullPolicy, fc); err != nil || state != "pending" || auth.Load() != before+1 {
			t.Fatalf("Full enrollment %q: %v", state, err)
		}
		if err := cfg.Collectors.Decide(ctx, fc.AgentID, "approve", time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := awaitWriter(ctx, fullPolicy, fc, false); err != nil {
			t.Fatal(err)
		}
		b := batch
		b.Node.Peers = append([]protocol.PeerLinkSample(nil), batch.Node.Peers...)
		diag := *batch.Node.LatestDiagnostic
		b.Node.LatestDiagnostic = &diag
		b.TargetNamespaceKey = fc.Namespace.Key()
		b.IdempotencyKey.AgentID, b.IdempotencyKey.InstanceID = fc.AgentID, fc.Namespace.InstanceID
		paths := map[protocol.PathType]protocol.PathCounters{}
		for _, k := range protocol.CorePaths() {
			paths[k] = protocol.PathCounters{}
		}
		f := full.Frame{Revision: ingest.FullRevision, Self: "second", Source: "mc-" + strings.Repeat("d", 32),
			Peers: map[string]protocol.CorePeer{"sender": {Generation: 1, Selected: protocol.PathTypeDERP, Paths: paths}}}
		var cursor full.Cursor
		if err := cursor.Attach(&b, f); err != nil {
			t.Fatal(err)
		}
		tok := protocol.NewSecretString(fc.Token)
		defer tok.Clear()
		if _, err := lite.Report(ctx, fullPolicy, tok, b); err != nil {
			t.Fatal(err)
		}
		chosen, err := readerSource(ctx, base, reader, fc.AgentID)
		if err != nil || !chosen.full || chosen.ns != fc.Namespace {
			t.Fatal("unbound Full perspective", err)
		}
		var details strings.Builder
		if err := selectedLinks(ctx, base, reader, chosen, true, &details); err != nil || !strings.Contains(details.String(), "derp") {
			t.Fatal("missing exclusive DERP link", err)
		}
		if err := selectedHistory(ctx, base, reader, chosen, "sender"); err != nil {
			t.Fatal(err)
		}
		if err := cfg.Collectors.Decide(ctx, fc.AgentID, "revoke", time.Now()); err != nil {
			t.Fatal(err)
		}
		if _, err := readerSource(ctx, base, reader, fc.AgentID); !errors.Is(err, errRoster) {
			t.Fatal("revoked Full still readable")
		}
	})
	before := auth.Load()
	lies.Store(true)
	if _, err := lite.Report(ctx, policy, token, batch); err == nil || auth.Load() != before {
		t.Fatal("replay bypassed proof")
	}
	lies.Store(false)
	offline.Store(true)
	if err := awaitWriter(ctx, policy, c, true); err != nil || auth.Load() != before {
		t.Fatalf("offline restart did not buffer locally: %v", err)
	}
	if err := awaitWriter(ctx, policy, c, false); !errors.Is(err, errJoin) || auth.Load() != before {
		t.Fatal("unapproved writer entered offline mode")
	}
	offline.Store(false)
	if err := cfg.Collectors.Decide(ctx, c.AgentID, "revoke", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := awaitWriter(ctx, policy, c, true); !errors.Is(err, errDenied) {
		t.Fatal("resumed revoked writer")
	}
	if _, err := readerSource(ctx, base, reader, c.AgentID); err == nil {
		t.Fatal("selected revoked writer")
	}
}
