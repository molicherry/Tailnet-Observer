//go:build windows || linux

package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"github.com/molicherry/Tailnet-Observer/test/testutil"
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

func TestCollectorApplianceDialIsRestrictedToProvenFull(t *testing.T) {
	target, err := parseJoin([]string{"100.64.0.1", "receiver", "test-net"})
	if err != nil {
		t.Fatal(err)
	}
	target.full = true
	full, err := newWriter(target, liveNode{id: "appliance", tailnet: "test-net", ip: netip.MustParseAddr("100.64.0.2")})
	if err != nil {
		t.Fatal(err)
	}
	called := 0
	sentinel := errors.New("test opener")
	open := applianceDial(func(_ context.Context, src netip.Addr, dst netip.AddrPort) (net.Conn, error) {
		called++
		if src != full.LocalIP || dst != netip.AddrPortFrom(full.ServerIP, fieldPort) {
			t.Fatal("wrong address pair")
		}
		return nil, sentinel
	})
	guarded := context.WithValue(t.Context(), applianceOpener{}, open)
	lc := installedCollector(true)
	if _, err := collectorPolicy(guarded, lc, testWriter(t)); !errors.Is(err, errProfile) {
		t.Fatal("accepted Lite on the guard channel")
	}
	if _, err := collectorPolicy(context.WithValue(t.Context(), applianceOpener{}, applianceDial(nil)), lc, full); !errors.Is(err, errProfile) {
		t.Fatal("a missing channel enabled implicit dialing")
	}
	plain, err := collectorPolicy(t.Context(), lc, full)
	if err != nil || plain.TailnetDialer == nil || plain.VerifyTailnetPeer == nil {
		t.Fatal("regular policy was lost")
	}
	policy, err := collectorPolicy(guarded, lc, full)
	if called != 0 {
		t.Fatal("unexpected connection during policy setup")
	}
	if runtime.GOOS != "linux" {
		if !errors.Is(err, errProfile) || busyBoxWriter != nil {
			t.Fatal("accepted a guard on an unsupported platform")
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	d, ok := policy.TailnetDialer.(*pinnedDialer)
	if !ok || !d.requireServerProof || d.wantID != target.ns.ServerNodeID || policy.VerifyTailnetPeer == nil ||
		d.target != netip.AddrPortFrom(target.ip, fieldPort) || policy.ExpectedServerNodeID != target.ns.ServerNodeID {
		t.Fatal("guard lost the receiver binding or proof")
	}
	if _, err := d.DialContext(t.Context(), "tcp", "127.0.0.1:8080"); !errors.Is(err, sdk.ErrUntrustedTransport) || called != 0 {
		t.Fatal("guard was invoked before destination checks")
	}
	if _, err := d.open(t.Context(), d.self.serverIP, d.target); !errors.Is(err, sentinel) || called != 1 {
		t.Fatal("guarded path did not use the injected opener")
	}
}

func TestCollectorProfileIsolation(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(testutil.TempDir(t), "collector")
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

// The HTTP handler, grants, server storage and reader are the real private
// implementations. Only the Tailnet transport and address lookup are local
// fixtures. Keep the same identity and proof checks in desktop tests.
type collectorTestServer struct {
	ctx           context.Context
	cfg           server.PrivateConfig
	db            *storage.Store
	reader        liteCredential
	base          sdk.DialPolicyConfig
	lies, offline atomic.Bool
	auth, proof   atomic.Int32
}

func newCollectorTestServer(t *testing.T) *collectorTestServer {
	t.Helper()
	return collectorTestServerAt(t, t.TempDir(), nil, 20*time.Second)
}

// A child and its replacement may open the same test databases in sequence.
// The optional wrapper observes acknowledgements before delivery to the writer.
func collectorTestServerAt(t *testing.T, dir string, wrap func(http.Handler) http.Handler, duration time.Duration) *collectorTestServer {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), duration)
	t.Cleanup(cancel)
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
	if wrap != nil {
		h = wrap(h)
	}
	lab := &collectorTestServer{ctx: ctx, cfg: cfg, db: db, reader: reader}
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
				lab.auth.Add(1)
			}
			if strings.HasSuffix(r.URL.Path, "/verify") {
				lab.proof.Add(1)
				if r.Header.Get("Authorization") != "" {
					t.Error("credential in proof")
				}
				if lab.offline.Load() {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				if lab.lies.Load() {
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
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	lab.base = sdk.DialPolicyConfig{ServerBaseURL: ns.ServerURL, ExpectedServerNodeID: ns.ServerNodeID, TransportMode: ns.Channel, ServerTailnetIP: "100.64.0.1", AllowTailnetHTTP: true, TailnetDialer: mem,
		VerifyTailnetPeer: func(context.Context, netip.Addr, string) error { return nil }}
	return lab
}

func TestCollectorJoinAndPinnedReadback(t *testing.T) {
	lab := newCollectorTestServer(t)
	ctx, cfg, ns, reader, base := lab.ctx, lab.cfg, lab.reader.Namespace, lab.reader, lab.base
	lies, offline, auth, proof := &lab.lies, &lab.offline, &lab.auth, &lab.proof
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
	if err := awaitWriter(ctx, policy, c, false, nil); err != nil {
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
		pendingCtx, cancelWait := context.WithCancel(ctx)
		defer cancelWait()
		var events []string
		report := func(state string) {
			events = append(events, state)
			if state == "pending" {
				cancelWait()
			}
		}
		if err := awaitWriter(pendingCtx, fullPolicy, fc, false, report); !errors.Is(err, context.Canceled) || strings.Join(events, ",") != "pending" {
			t.Fatal("pending writer incorrectly approved or failed to stop")
		}
		if err := cfg.Collectors.Decide(ctx, fc.AgentID, "approve", time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := awaitWriter(ctx, fullPolicy, fc, false, report); err != nil || strings.Join(events, ",") != "pending,active" {
			t.Fatal("confirmed approval event", err)
		}
		var cursor full.Cursor
		b := fullReadbackBatch(t, batch, fc, &cursor, 1)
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
		if err := selectedLinks(ctx, base, reader, chosen, true, &details); err != nil ||
			!strings.Contains(details.String(), "No fresh sample") || strings.Contains(details.String(), "derp") || strings.Contains(details.String(), "direct_ipv4") {
			t.Fatal("stale Full baseline exposed as current", err)
		}
		if err := selectedHistory(ctx, base, reader, chosen, "sender"); err != nil {
			t.Fatal(err)
		}
		checkFullReadback(t, ctx, base, reader, chosen, 1)
		for seq := uint64(2); seq <= 3; seq++ {
			b = fullReadbackBatch(t, batch, fc, &cursor, seq)
			if _, err := lite.Report(ctx, fullPolicy, tok, b); err != nil {
				t.Fatal(err)
			}
		}
		// A lost ACK must not double-count either link.
		if _, err := lite.Report(ctx, fullPolicy, tok, b); err != nil {
			t.Fatal("repeated Full batch", err)
		}
		details.Reset()
		if err := selectedLinks(ctx, base, reader, chosen, true, &details); err != nil ||
			!strings.Contains(details.String(), "Business 1, monitor 1") ||
			!strings.Contains(details.String(), "second -> sender  business  active  derp") ||
			!strings.Contains(details.String(), "second -> srv  monitor  active  direct_ipv4") {
			t.Fatal("missing current business or monitor path", err)
		}
		checkFullReadback(t, ctx, base, reader, chosen, 3)
		if err := cfg.Collectors.Decide(ctx, fc.AgentID, "revoke", time.Now()); err != nil {
			t.Fatal(err)
		}
		if _, err := readerSource(ctx, base, reader, fc.AgentID); !errors.Is(err, errRoster) {
			t.Fatal("revoked Full still readable")
		}
		checkRevokedHistory(t, ctx, base, reader, chosen)
	})
	before := auth.Load()
	lies.Store(true)
	if _, err := lite.Report(ctx, policy, token, batch); err == nil || auth.Load() != before {
		t.Fatal("replay bypassed proof")
	}
	lies.Store(false)
	offline.Store(true)
	var notices []string
	report := func(state string) { notices = append(notices, state) }
	if err := awaitWriter(ctx, policy, c, true, report); err != nil || auth.Load() != before || strings.Join(notices, ",") != "buffering" {
		t.Fatalf("offline restart did not buffer locally: %v", err)
	}
	if err := awaitWriter(ctx, policy, c, false, report); !errors.Is(err, errJoin) || auth.Load() != before || len(notices) != 1 {
		t.Fatal("unapproved writer entered offline mode")
	}
	offline.Store(false)
	if err := cfg.Collectors.Decide(ctx, c.AgentID, "revoke", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := awaitWriter(ctx, policy, c, true, report); !errors.Is(err, errDenied) || len(notices) != 1 {
		t.Fatal("resumed revoked writer")
	}
	if _, err := readerSource(ctx, base, reader, c.AgentID); err == nil {
		t.Fatal("selected revoked writer")
	}
}

// Mirror the two peers read by the field check. A nonzero baseline and
// different rates make it observable if either peer contributes to the other.
func fullReadbackBatch(t *testing.T, b protocol.TelemetryBatch, writer liteCredential, cursor *full.Cursor, seq uint64) protocol.TelemetryBatch {
	t.Helper()
	b.Node.OS = "linux"
	monitor := b.Node.Peers[0]
	monitor.PeerNodeID = writer.Namespace.ServerNodeID
	b.Node.Peers = []protocol.PeerLinkSample{b.Node.Peers[0], monitor}
	d := *b.Node.LatestDiagnostic
	b.Node.LatestDiagnostic = &d
	b.BatchID = "full-" + strconv.FormatUint(seq, 10)
	d.SnapshotID = b.BatchID
	// Only the first capture lies outside the one-minute freshness window.
	d.CapturedAt = d.CapturedAt.Add(-61*time.Second + time.Duration(seq-1)*30*time.Second)
	d.MonotonicOffsetNS = int64(seq) * int64(30*time.Second)
	b.TargetNamespaceKey = writer.Namespace.Key()
	b.IdempotencyKey.AgentID, b.IdempotencyKey.InstanceID, b.IdempotencyKey.Sequence = writer.AgentID, writer.Namespace.InstanceID, seq
	peer := func(path protocol.PathType, counters protocol.PathCounters) protocol.CorePeer {
		paths := make(map[protocol.PathType]protocol.PathCounters)
		for _, k := range protocol.CorePaths() {
			paths[k] = protocol.PathCounters{}
		}
		paths[path] = counters
		return protocol.CorePeer{Generation: 1, Selected: path, Paths: paths}
	}
	f := full.Frame{
		Revision: ingest.FullRevision, Self: b.Node.Binding.NodeID, Source: "mc-" + strings.Repeat("d", 32),
		Peers: map[string]protocol.CorePeer{
			"sender": peer(protocol.PathTypeDERP, protocol.PathCounters{
				TxBytes: 300 * seq, RxBytes: 250 * seq, TxPackets: 4 * seq, RxPackets: 5 * seq,
			}),
			monitor.PeerNodeID: peer(protocol.PathTypeDirectIPv4, protocol.PathCounters{
				TxBytes: 700 * seq, RxBytes: 900 * seq, TxPackets: 6 * seq, RxPackets: 8 * seq,
			}),
		},
	}
	if err := cursor.Attach(&b, f); err != nil {
		t.Fatal(err)
	}
	return b
}

func checkFullReadback(t *testing.T, ctx context.Context, policy sdk.DialPolicyConfig, reader liteCredential, sel readSelection, samples int) {
	t.Helper()
	for peer, want := range map[string]history.PathTotal{
		"sender":            {Path: protocol.PathTypeDERP, TxBytes: 600, RxBytes: 500, TxPackets: 8, RxPackets: 10},
		sel.ns.ServerNodeID: {Path: protocol.PathTypeDirectIPv4, TxBytes: 1400, RxBytes: 1800, TxPackets: 12, RxPackets: 16},
	} {
		var r server.LinkHistory
		if !readPinnedJSON(ctx, policy, reader.Token, sel.prefix+"links/"+peer+"/history", http.StatusOK, &r) ||
			!expectedHistory(r, sel.ns, peer) || r.Traffic == nil || !validTraffic(r, true) {
			t.Fatalf("invalid private Full history for %s", peer)
		}
		tr := r.Traffic
		if r.Samples != samples || r.Excluded != 0 || tr.Intervals != samples-1 || tr.CoveredMS != int64(samples-1)*30000 ||
			tr.Breaks != 0 || tr.Resets != 0 || tr.EventGaps != 0 {
			t.Fatalf("unexpected interval coverage for %s: samples=%d excluded=%d traffic=%+v", peer, r.Samples, r.Excluded, tr)
		}
		// validTraffic requires no path totals until the first closed interval.
		for _, got := range tr.Paths {
			expected := history.PathTotal{Path: got.Path}
			if got.Path == want.Path {
				expected = want
			}
			if got != expected {
				t.Fatalf("traffic for %s: got %+v, want %+v", peer, got, expected)
			}
		}
	}
}

func checkRevokedHistory(t *testing.T, ctx context.Context, policy sdk.DialPolicyConfig, reader liteCredential, sel readSelection) {
	t.Helper()
	client, err := sdk.NewVerifiedHTTPClient(policy)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	for _, peer := range []string{"sender", sel.ns.ServerNodeID} {
		url := client.BaseURL.JoinPath(sel.prefix, "links", peer, "history")
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url.String(), nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+reader.Token)
		resp, err := client.HTTPClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if err := resp.Body.Close(); err != nil || resp.StatusCode != http.StatusNotFound {
			t.Fatalf("revoked Full history for %s: HTTP %d, close=%v", peer, resp.StatusCode, err)
		}
	}
}
