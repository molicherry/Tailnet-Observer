package embedded

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"github.com/molicherry/Tailnet-Observer/test/testutil"
)

type testCore struct {
	target, pin          string
	badPeer, wrongSocket atomic.Bool
	dials, connected     atomic.Int32
	timeouts, deadlines  atomic.Int32
	lastErrno            atomic.Uint32
}
type localConn struct {
	net.Conn
	remote net.Addr
}

func (c localConn) RemoteAddr() net.Addr { return c.remote }

func (a *testCore) Verify(ctx context.Context, node string, ip netip.Addr, server string) error {
	if a.badPeer.Load() || node != "phone" || ip.String() != a.pin || server != "server" {
		return errors.New("untrusted peer")
	}
	return ctx.Err()
}

func (a *testCore) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	a.dials.Add(1)
	if network != "tcp" || addr != net.JoinHostPort(a.pin, "8080") {
		return nil, errors.New("unexpected dial")
	}
	c, err := (&net.Dialer{}).DialContext(ctx, network, a.target)
	if err != nil {
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() {
			a.timeouts.Add(1)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			a.deadlines.Add(1)
		}
		var errno syscall.Errno
		if errors.As(err, &errno) {
			a.lastErrno.Store(uint32(errno))
		}
		return nil, err
	}
	a.connected.Add(1)
	if a.wrongSocket.Load() {
		return c, nil
	}
	return localConn{c, net.TCPAddrFromAddrPort(netip.MustParseAddrPort(addr))}, nil
}

func (a *testCore) Status(context.Context) ([]byte, error) {
	return []byte(`{"AuthURL":"synthetic-business-content","BackendState":"Running","Self":{"OS":"android","ID":"phone","TailscaleIPs":["100.64.0.2"]},"Peer":{"tskey-synthetic":{"ID":"other","Active":true,"CurAddr":"192.0.2.1:1234"}}}`), nil
}
func (a *testCore) Capture(context.Context) (Frame, error) {
	paths := map[protocol.PathType]protocol.PathCounters{}
	for _, k := range protocol.CorePaths() {
		paths[k] = protocol.PathCounters{}
	}
	paths[protocol.PathTypePeerRelay] = protocol.PathCounters{TxBytes: 309, TxPackets: 2}
	return Frame{Revision: Revision, Source: "mc-" + strings.Repeat("c", 32), Self: "phone", Dials: &DialCounts{Total: 6, Failed: 2},
		Peers: map[string]protocol.CorePeer{"other": {Generation: 1, Selected: protocol.PathTypePeerRelay, Paths: paths}}}, nil
}

func TestEmbeddedPrivateWriter(t *testing.T) {
	exerciseWriter(t, "100.64.0.1", false)
}

// Use the unmodified writer through a real TLS handshake. httptest's
// temporary trust pool is confined to one child test process. Never add a
// production flag, change the OS trust store or change other tests' roots.
func TestEmbeddedPrivateHTTPS(t *testing.T) {
	const env = "OBSERVER_TEST_WRITER_HTTPS"
	pins := []string{"100.64.0.1", "fd7a:115c:a1e0::1"}
	if pin := os.Getenv(env); pin != "" {
		if (pin != pins[0] && pin != pins[1]) || os.Getenv("GODEBUG") != "x509usefallbackroots=1" {
			t.Fatal("unexpected TLS fixture")
		}
		exerciseWriter(t, pin, true)
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for i, pin := range pins {
		t.Run([]string{"IPv4", "IPv6"}[i], func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, "-test.run=^TestEmbeddedPrivateHTTPS$", "-test.v")
			cmd.Env = append(os.Environ(), "GODEBUG=x509usefallbackroots=1", env+"="+pin)
			output, err := cmd.CombinedOutput()
			if err != nil || !bytes.Contains(output, []byte("--- PASS: TestEmbeddedPrivateHTTPS (")) {
				t.Fatalf("TLS writer subprocess failed: %v\n%s", err, output)
			}
		})
	}
}

func exerciseWriter(t *testing.T, pin string, secure bool) {
	t.Helper()
	ctx := t.Context()
	ns := protocol.NamespaceBinding{LocalNodeID: "primary", ServerNodeID: "server", TailnetID: "network", InstanceID: "main", ServerURL: "http://100.64.0.1:8080", Channel: protocol.TransportModeSchemeATailnetHTTP}
	if secure {
		ns.ServerURL, ns.Channel = "https://example.com:8080", protocol.TransportModeSchemeCPublicDomainHTTPS
	}
	token, g, err := ingest.IssueEmbedded(ns, pin, "phone")
	if err != nil {
		t.Fatal(err)
	}
	defer token.Clear()
	defer g.Bearer.Clear()
	cfg := Config{Server: ns.ServerURL, ServerNodeID: "server", StateDir: testutil.TempDir(t), Self: "phone", Token: token}
	host := &testCore{pin: pin}
	if secure {
		cfg.ServerTailnetIP = pin
	}
	for _, field := range []string{"node", "server", "target", "pin"} {
		changed := cfg
		switch field {
		case "node":
			changed.Self = "another"
		case "server":
			changed.ServerNodeID = "wrong"
		case "target":
			changed.Server = "https://other.example.com"
		case "pin":
			changed.ServerTailnetIP = "100.64.0.3"
		}
		if !errors.Is(Run(ctx, changed, host), ingest.ErrEmbeddedBinding) || host.dials.Load() != 0 {
			t.Fatal("changed target attempted delivery")
		}
	}
	if files, err := os.ReadDir(cfg.StateDir); err != nil || len(files) != 0 {
		t.Fatal("unbound queue created")
	}
	p := server.PrivateConfig{Namespace: ns, AgentID: "main", ReaderNodeID: "reader", AgentDigest: sha256.Sum256([]byte("test-writer")), ReaderDigest: sha256.Sum256([]byte("test-reader")),
		WhoIs: func(context.Context, string) (string, error) { return "phone", nil }}
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "metrics.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	access, err := storage.OpenCollectorAccess(ctx, filepath.Join(t.TempDir(), "grants.sqlite"), server.WebScope(p))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := access.Close(); err != nil {
			t.Error(err)
		}
	}()
	p.Collectors = access
	state, err := access.RequestMode(ctx, ns, "phone", sha256.Sum256([]byte(g.Bearer.Value())), time.Now(), protocol.AgentModeEmbedded)
	if err != nil || state != "pending" {
		t.Fatal("issue", err)
	}
	h, err := server.NewPrivateHandler(db, p)
	if err != nil {
		t.Fatal(err)
	}
	var proof, authorized, uploads atomic.Int32
	var badProof atomic.Bool
	responses := make(chan int, 8)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if secure && (r.TLS == nil || r.TLS.ServerName != "example.com" || r.Host != "example.com:8080") {
			t.Error("lost TLS identity or host")
		}
		// Force both registration and POST to open a fresh connection.
		// Each must obtain its own anonymous proof before sending a bearer.
		w.Header().Set("Connection", "close")
		r.RemoteAddr = "100.64.0.2:7777"
		if r.URL.Path == "/api/v1/collectors/embedded/verify" {
			if r.Header.Get("Authorization") != "" {
				t.Error("credential sent in proof")
			}
			proof.Add(1)
			if badProof.Load() {
				http.Error(w, "synthetic-business-content", http.StatusForbidden)
				return
			}
			h.ServeHTTP(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+g.Bearer.Value() {
			t.Error("unexpected credential")
		}
		authorized.Add(1)
		if r.URL.Path == "/api/v1/telemetry/batch" {
			uploads.Add(1)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		w.WriteHeader(rec.Code)
		if _, err := w.Write(rec.Body.Bytes()); err != nil {
			t.Error("response interrupted")
		}
		if rec.Code != http.StatusNoContent {
			responses <- rec.Code
		}
	}))
	var namedHello, otherHello atomic.Int32
	if secure {
		srv.TLS = &tls.Config{GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			switch hello.ServerName {
			case "example.com":
				namedHello.Add(1)
			case "wrong.invalid":
				otherHello.Add(1)
			default:
				t.Error("unexpected TLS server name")
			}
			return nil, nil // leave the test server's certificate and settings intact
		}}
		srv.StartTLS()
	} else {
		srv.Start()
	}
	defer srv.Close()
	host.target = srv.Listener.Addr().String()
	pol := privatePolicy(host, g)
	// A failed TCP dial also fails verification. Require positive evidence
	// that each rejection reached the intended socket, TLS or HTTP stage.
	type trace struct {
		attempts, connected, namedHello, otherHello, proofs, authorized int32
	}
	snapshot := func() trace {
		return trace{host.dials.Load(), host.connected.Load(), namedHello.Load(), otherHello.Load(), proof.Load(), authorized.Load()}
	}
	var want trace
	verify := func(stage string, policy sdk.DialPolicyConfig) {
		t.Helper()
		err := policy.VerifyTailnetPeer(ctx, netip.MustParseAddr(pin), ns.ServerNodeID)
		got := snapshot()
		if !errors.Is(err, sdk.ErrPeerVerificationFailed) || got != want {
			t.Fatalf("rejection=%s expected_error=%t got=%+v want=%+v net_timeout_flags=%d deadlines=%d last_errno=%d",
				stage, errors.Is(err, sdk.ErrPeerVerificationFailed), got, want, host.timeouts.Load(), host.deadlines.Load(), host.lastErrno.Load())
		}
	}
	host.badPeer.Store(true)
	verify("peer", pol)
	host.badPeer.Store(false)
	host.wrongSocket.Store(true)
	want.attempts++
	want.connected++
	verify("socket", pol)
	host.wrongSocket.Store(false)
	if secure {
		// The initial, untrusted certificate must fail before the first
		// HTTP proof. Even after trusting it, a different hostname fails.
		want.attempts++
		want.connected++
		want.namedHello++
		verify("untrusted_certificate", pol)
		roots := x509.NewCertPool()
		roots.AddCert(srv.Certificate())
		x509.SetFallbackRoots(roots)
		wrong := ns
		wrong.ServerURL = "https://wrong.invalid:8080"
		other, mismatched, err := ingest.IssueEmbedded(wrong, pin, "phone")
		if err != nil {
			t.Fatal("prepare wrong-host test", err)
		}
		defer other.Clear()
		defer mismatched.Bearer.Clear()
		want.attempts++
		want.connected++
		want.otherHello++
		verify("certificate_name", privatePolicy(host, mismatched))
	}
	badProof.Store(true)
	want.attempts++
	want.connected++
	if secure {
		want.namedHello++
	}
	want.proofs++
	verify("rejected_proof", pol)
	badProof.Store(false)
	run := func(stage string, expected ...int) {
		t.Helper()
		live, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		before := snapshot()
		var retries atomic.Int32
		// The HTTP handler sees the result before the client can read it.
		// Stop only after the queue commits the ACK or pauses on rejection.
		processed := make(chan int, len(expected))
		session := cfg
		session.Notify = func(message string) {
			var status int
			switch message {
			case "Embedded snapshot acknowledged":
				status = http.StatusOK
			case "Embedded delivery paused: authorization rejected":
				status = http.StatusUnauthorized
			case "Embedded delivery delayed: pending snapshots retained":
				retries.Add(1)
				return
			default:
				t.Error("unexpected writer notification", stage)
				return
			}
			select {
			case processed <- status:
			default:
				t.Error("extra writer result", stage)
			}
		}
		done := make(chan error, 1)
		go func() { done <- Run(live, session, host) }()
		defer func() {
			t.Logf("stage=%s before=%+v after=%+v retries=%d net_timeout_flags=%d deadlines=%d last_errno=%d",
				stage, before, snapshot(), retries.Load(), host.timeouts.Load(), host.deadlines.Load(), host.lastErrno.Load())
		}()
		wait := func(source string, results <-chan int, code int) {
			t.Helper()
			select {
			case got := <-results:
				if got != code {
					cancel()
					<-done
					t.Fatalf("stage=%s unexpected %s response %d, want %d", stage, source, got, code)
				}
			case err := <-done:
				t.Fatalf("stage=%s early exit waiting for %s: %v", stage, source, err)
			case <-live.Done():
				cancel()
				<-done
				t.Fatalf("stage=%s timeout waiting for %s", stage, source)
			}
		}
		for _, code := range expected {
			wait("server", responses, code)
			wait("writer", processed, code)
		}
		if err := Run(live, cfg, host); !errors.Is(err, ingest.ErrEmbeddedBinding) {
			cancel()
			<-done
			t.Fatal("duplicate shared outbound")
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal("stop failed", err)
		}
		if len(processed) != 0 || len(responses) != 0 {
			t.Fatal("unconsumed writer or server response", stage)
		}
	}
	run("pending", http.StatusUnauthorized)
	if uploads.Load() != 0 {
		t.Fatal("pending writer submitted data")
	}
	dir := filepath.Join(cfg.StateDir, "observer-private")
	raw, err := os.ReadFile(filepath.Join(dir, g.Agent+".sqlite"))
	if err != nil || len(raw) == 0 {
		t.Fatal("missing queued observation", err)
	}
	for _, v := range []string{token.Value(), g.Bearer.Value(), "tskey-synthetic", "synthetic-business-content", "192.0.2.1"} {
		if bytes.Contains(raw, []byte(v)) {
			t.Fatal("sensitive queue content")
		}
	}
	if !secure {
		t.Run("switch-target-with-backlog", func(t *testing.T) {
			checkTargetChange(t, cfg, filepath.Join(dir, g.Agent+".sqlite"), raw)
		})
	}
	if err := access.Decide(ctx, g.Agent, "approve", time.Now()); err != nil {
		t.Fatal(err)
	}
	run("approved", http.StatusOK, http.StatusOK)
	nodes, err := db.Nodes(ctx, "network")
	if err != nil || len(nodes) != 1 || nodes[0].Snapshot == nil {
		t.Fatal("embedded history missing", err)
	}
	snap := nodes[0].Snapshot
	if snap.AgentMode != protocol.AgentModeEmbedded || snap.OS != "android" || snap.Core == nil || snap.Core.Peers["other"].Paths[protocol.PathTypePeerRelay].TxBytes != 309 || snap.Underlay == nil || snap.Underlay.TotalDials != 6 || snap.Underlay.FailedDials != 2 || snap.Underlay.Records != nil {
		t.Fatal("lost layer attribution")
	}
	if err := access.Decide(ctx, g.Agent, "revoke", time.Now()); err != nil {
		t.Fatal(err)
	}
	run("revoked", http.StatusUnauthorized)
	if uploads.Load() != 2 || authorized.Load() != 6 || proof.Load() != 7 {
		t.Fatalf("unexpected proof/replay/credential count %d/%d/%d", proof.Load(), uploads.Load(), authorized.Load())
	}
}
