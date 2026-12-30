package lite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

type loopDial string

func (d loopDial) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if addr != "100.64.0.1:8080" || d == "" {
		return nil, errors.New("refused unexpected address")
	}
	return (&net.Dialer{}).DialContext(ctx, network, string(d))
}

func continuousFixture(t *testing.T) (ContinuousConfig, protocol.NodeSnapshot) {
	t.Helper()
	ns := protocol.NamespaceBinding{ServerNodeID: "server", LocalNodeID: "sender", TailnetID: "tn", InstanceID: "instance",
		ServerURL: "http://100.64.0.1:8080", Channel: protocol.TransportModeSchemeATailnetHTTP}
	node, err := ParseStatus([]byte(`{"BackendState":"Running","Self":{"ID":"sender","TailscaleIPs":["100.64.0.2"]}}`), ns.TailnetID)
	if err != nil {
		t.Fatal(err)
	}
	cfg := ContinuousConfig{
		QueuePath: filepath.Join(t.TempDir(), "queue.sqlite"), Namespace: ns, AgentID: "agent",
		Token: protocol.NewSecretString("synthetic-private-marker"),
		Policy: sdk.DialPolicyConfig{
			TransportMode: ns.Channel, ServerBaseURL: ns.ServerURL, ServerTailnetIP: "100.64.0.1",
			ExpectedServerNodeID: ns.ServerNodeID, AllowTailnetHTTP: true, TailnetDialer: loopDial(""),
			VerifyTailnetPeer: func(_ context.Context, ip netip.Addr, id string) error {
				if ip.String() != "100.64.0.1" || id != ns.ServerNodeID {
					return sdk.ErrPeerVerificationFailed
				}
				return nil
			},
		},
		Collect: func(context.Context) (protocol.NodeSnapshot, error) { return node, nil },
	}
	return cfg, node
}

func testOutbox(t *testing.T, cfg ContinuousConfig) *outbox {
	t.Helper()
	q, err := openOutbox(t.Context(), cfg.QueuePath, cfg.Namespace, cfg.AgentID, cfg.Policy.ServerTailnetIP)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := q.close(); err != nil {
			t.Error(err)
		}
	})
	return q
}

func TestOutboxLossAndTargetIsolation(t *testing.T) {
	ctx := t.Context()
	cfg, node := continuousFixture(t)
	q := testOutbox(t, cfg)
	s := newSampler()
	now := time.Now()
	add := func(wantGap bool) {
		t.Helper()
		b := s.batch(q, node, now)
		if gap, err := q.record(ctx, now, b); err != nil || gap != wantGap {
			t.Fatalf("record gap=%v err=%v", gap, err)
		}
	}
	add(false)
	oldID, first, err := q.first(ctx, now)
	if err != nil || first == nil || first.Node.LatestDiagnostic.OfflineCacheStatus != protocol.OfflineCacheEmpty {
		t.Fatal("missing initial snapshot")
	}
	raw, err := encodePending(first)
	if err != nil {
		t.Fatal(err)
	}
	q.maxBytes = int64(len(raw) + 128)
	now = now.Add(sampleInterval)
	add(true)
	if err := q.acknowledge(ctx, oldID); err != nil {
		t.Fatal(err)
	}
	id, b, err := q.first(ctx, now)
	if err != nil || id <= oldID || b == nil || b.IdempotencyKey.Sequence != 2 ||
		b.Node.LatestDiagnostic.OfflineCacheStatus != protocol.OfflineCacheDegradedDropped {
		t.Fatal("late ACK removed a newer row or eviction hidden")
	}
	now = now.Add(protocol.DefaultDiskSpoolRetention)
	if _, b, err := q.first(ctx, now); err != nil || b != nil {
		t.Fatal("expired snapshot retained")
	}
	add(true)
	if err := q.close(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"agent", "url", "instance", "ip"} {
		ns, agent, ip := cfg.Namespace, cfg.AgentID, cfg.Policy.ServerTailnetIP
		switch change {
		case "agent":
			agent = "other"
		case "url":
			ns.ServerURL = "http://100.64.0.3:8080"
		case "instance":
			ns.InstanceID = "other"
		case "ip":
			ip = "100.64.0.3"
		}
		if box, err := openOutbox(ctx, cfg.QueuePath, ns, agent, ip); !errors.Is(err, errTarget) || box != nil {
			t.Fatalf("queue reused after %s change", change)
		}
	}
	q = testOutbox(t, cfg)
	if _, b, err := q.first(ctx, now); err != nil || b == nil || b.IdempotencyKey.Sequence != 3 {
		t.Fatal("reopen lost the original data")
	}
	if _, err := q.db.ExecContext(ctx, "UPDATE pending SET payload=x'00'"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := q.first(ctx, now); !errors.Is(err, errOutbox) {
		t.Fatal("corrupt pending row was trusted")
	}
}

func TestContinuousRestartAfterLostACK(t *testing.T) {
	cfg, _ := continuousFixture(t)
	testRestartAfterLostACK(t, cfg, false)
}

func TestContinuousPresenceAfterLostACK(t *testing.T) {
	cfg, _ := continuousFixture(t)
	node, err := ParseStatus([]byte(`{
		"BackendState":"Running","MagicDNSSuffix":"network.invalid",
		"Self":{"ID":"sender","HostName":"old","DNSName":"desk-1.network.invalid.","Online":true,"TailscaleIPs":["100.64.0.2"]},
		"Peer":{"a":{"ID":"other","DNSName":"desk-2.network.invalid.","Online":false,"Expired":true,"KeyExpiry":"2001-01-01T00:00:00Z"}}
	}`), cfg.Namespace.TailnetID)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Collect = func(context.Context) (protocol.NodeSnapshot, error) { return node, nil }
	testRestartAfterLostACK(t, cfg, true)
}

func testRestartAfterLostACK(t *testing.T, cfg ContinuousConfig, withPresence bool) {
	t.Helper()
	db, err := storage.Open(t.Context(), filepath.Join(t.TempDir(), "receiver.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	h, err := server.NewPrivateHandler(db, server.PrivateConfig{
		Namespace: cfg.Namespace, AgentID: cfg.AgentID, ReaderNodeID: "reader",
		AgentDigest: sha256.Sum256([]byte(cfg.Token.Value())), ReaderDigest: sha256.Sum256([]byte("test-reader")),
		WhoIs: func(context.Context, string) (string, error) { return cfg.Namespace.LocalNodeID, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	var uploads, registrations atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		health := r.Header.Values(protocol.QueueHealthHeader)
		if r.URL.Path == "/api/v1/agents/register" {
			if len(health) != 0 {
				t.Error("queue details on registration")
			}
			registrations.Add(1)
		}
		first := false
		if r.URL.Path == "/api/v1/telemetry/batch" {
			attempt := uploads.Add(1)
			first = attempt == 1
			if attempt == 2 && len(health) != 0 {
				t.Error("prior session replay reported a new process queue")
			}
			if attempt != 2 && (len(health) != 1 || health[0] != "1/0/0/0") {
				t.Error("live empty queue did not report explicit zeroes", attempt)
			}
		}
		if first {
			// Simulate a network failure after the SQLite commit.
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			if rec.Code != http.StatusOK {
				t.Errorf("receiver failed: %d", rec.Code)
			}
			http.Error(w, "synthetic-private-marker", http.StatusServiceUnavailable)
			return
		}
		h.ServeHTTP(w, r)
	}))
	defer ts.Close()
	cfg.Policy.TailnetDialer = loopDial(ts.Listener.Addr().String())
	dials := trackTestDials(t, &cfg)
	var receipt time.Time
	var diagnostic protocol.DiagnosticSnapshot
	for round := 0; round < 2; round++ {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		var acks int
		cfg.Notify = func(msg string) {
			if strings.Contains(msg, cfg.Token.Value()) {
				t.Error("credential surfaced")
			}
			if round == 0 {
				if !strings.Contains(msg, "delayed") {
					t.Errorf("unexpected initial result (registrations=%d uploads=%d)", registrations.Load(), uploads.Load())
				}
				cancel()
				return
			}
			if !strings.Contains(msg, "acknowledged") {
				t.Errorf("unexpected retry result (acks=%d registrations=%d uploads=%d)", acks, registrations.Load(), uploads.Load())
				cancel()
				return
			}
			acks++
			if acks == 1 {
				nodes, err := db.Nodes(ctx, "tn")
				if err != nil || len(nodes) != 1 || nodes[0].ReceivedAt == nil || nodes[0].Snapshot == nil ||
					nodes[0].Snapshot.LatestDiagnostic == nil || !nodes[0].ReceivedAt.Equal(receipt) ||
					nodes[0].Snapshot.LatestDiagnostic.SnapshotID != diagnostic.SnapshotID {
					t.Error("replay changed the original receipt")
				}
			} else {
				cancel()
			}
		}
		err := RunContinuous(ctx, cfg)
		cancel()
		if err != context.Canceled {
			t.Fatalf("unexpected shutdown %v", err)
		}
		nodes, err := db.Nodes(t.Context(), "tn")
		if err != nil || len(nodes) != 1 || nodes[0].ReceivedAt == nil || nodes[0].Snapshot == nil || nodes[0].Snapshot.LatestDiagnostic == nil {
			t.Fatalf("missing server receipt after round %d (dials=%d failed=%d timeouts=%d errno=%d registrations=%d uploads=%d nodes=%d read_failed=%t)", round, dials.attempts.Load(), dials.failed.Load(), dials.timeout.Load(), dials.lastErrno.Load(), registrations.Load(), uploads.Load(), len(nodes), err != nil)
		}
		if h := nodes[0].Queue; h == nil || *h != (protocol.QueueHealth{}) {
			t.Fatal("missing committed zero counts")
		}
		if withPresence {
			snapshot := nodes[0].Snapshot
			if snapshot.Presence.MachineName != "desk-1" || snapshot.Presence.Online == nil ||
				!*snapshot.Presence.Online || len(snapshot.Peers) != 1 {
				t.Fatal("collector presence lost during delivery")
			}
			p := snapshot.Peers[0].Presence
			if p.MachineName != "desk-2" || p.Online == nil || *p.Online || !p.KeyExpired ||
				!p.KeyExpiry.Equal(time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)) {
				t.Fatal("peer status changed during delivery")
			}
		}
		got := nodes[0].Snapshot.LatestDiagnostic
		if round == 0 {
			receipt = *nodes[0].ReceivedAt
			diagnostic = *got
			data, err := os.ReadFile(cfg.QueuePath)
			if err != nil || !bytes.Contains(data, []byte(got.SnapshotID)) || bytes.Contains(data, []byte(cfg.Token.Value())) {
				t.Fatal("queue payload not durable or token persisted")
			}
		} else if acks != 2 || uploads.Load() != 3 || got.BootID == diagnostic.BootID || !got.CapturedAt.After(diagnostic.CapturedAt) ||
			got.OfflineCacheStatus != protocol.OfflineCacheBuffering {
			t.Fatal("backlog not drained before fresh session")
		}
	}
	if _, b, err := testOutbox(t, cfg).first(t.Context(), time.Now()); err != nil || b != nil {
		t.Fatal("acknowledged backlog retained")
	}
}

func TestContinuousStillSamplesWhileBlocked(t *testing.T) {
	cfg, node := continuousFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ticks := make(chan time.Time, 2)
	collects := 0
	cfg.Collect = func(context.Context) (protocol.NodeSnapshot, error) {
		collects++
		if collects == 3 {
			cancel()
		}
		return node, nil
	}
	var checks atomic.Int32
	cfg.Policy.VerifyTailnetPeer = func(c context.Context, _ netip.Addr, _ string) error {
		checks.Add(1)
		ticks <- time.Now()
		ticks <- time.Now()
		<-c.Done()
		return c.Err()
	}
	if err := runContinuous(ctx, cfg, ticks); !errors.Is(err, context.Canceled) || collects != 3 || checks.Load() != 1 {
		t.Fatalf("network blocked collection or cancellation %v", err)
	}
	q := testOutbox(t, cfg)
	var count int
	if q.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM pending").Scan(&count) != nil || count != 2 {
		t.Fatal("sampling stopped during pending network I/O")
	}
}

// Count attempts separately from handler calls. A delivery notification
// can cancel the test even when the server never receives a request.
type testDialStats struct {
	dialer                    sdk.Dialer
	attempts, failed, timeout atomic.Int32
	lastErrno                 atomic.Uint32
}

// A missing grant or ACK can precede the first HTTP request. Preserve the
// original dialer's error and call count. Never print the request URL or
// infer a timeout solely from net.Error on Windows.
func trackTestDials(t *testing.T, cfg *ContinuousConfig) *testDialStats {
	t.Helper()
	d := &testDialStats{dialer: cfg.Policy.TailnetDialer}
	cfg.Policy.TailnetDialer = d
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("dials=%d failed_dials=%d net_timeouts=%d last_errno=%d",
				d.attempts.Load(), d.failed.Load(), d.timeout.Load(), d.lastErrno.Load())
		}
	})
	return d
}

func (d *testDialStats) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	d.attempts.Add(1)
	conn, err := d.dialer.DialContext(ctx, network, addr)
	if err != nil {
		d.failed.Add(1)
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			d.timeout.Add(1)
		}
		if code := TransportErrnoForTest(err); code != 0 {
			d.lastErrno.Store(code)
		}
	}
	return conn, err
}

// TransportErrnoForTest reports only the numeric cause, never a URL, a
// transport error string or a token. Zero means no OS error was available.
func TransportErrnoForTest(err error) uint32 {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return uint32(errno)
	}
	return 0
}

func TestTrackDialsPreservesSystemFailure(t *testing.T) {
	if TransportErrnoForTest(nil) != 0 || TransportErrnoForTest(errors.New("10060")) != 0 {
		t.Fatal("a missing error or a message must not be treated as an OS code")
	}
	want := &net.OpError{Op: "dial", Net: "tcp", Err: &os.SyscallError{Syscall: "connect", Err: syscall.Errno(10060)}}
	refused := &unreachableTestDialer{cause: want}
	var cfg ContinuousConfig
	cfg.Policy.TailnetDialer = refused
	d := trackTestDials(t, &cfg)
	conn, err := cfg.Policy.TailnetDialer.DialContext(t.Context(), "tcp", "100.64.0.1:8080")
	if conn != nil || err != want || refused.calls.Load() != 1 || d.attempts.Load() != 1 ||
		d.failed.Load() != 1 || d.lastErrno.Load() != 10060 {
		t.Fatal("test dialer changed the exchange or lost the system error")
	}
}

func TestContinuousUnreachableBeforeRegistration(t *testing.T) {
	t.Run("unreachable", func(t *testing.T) {
		testPendingAfterDialFailure(t, sdk.ErrTailnetUnreachable, 0)
	})
	t.Run("timeout", func(t *testing.T) {
		testPendingAfterDialFailure(t, &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}, 1)
	})
}

func testPendingAfterDialFailure(t *testing.T, cause error, wantTimeouts int32) {
	t.Helper()
	cfg, _ := continuousFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	unreachable := &unreachableTestDialer{cause: cause}
	dials := &testDialStats{dialer: unreachable}
	cfg.Policy.TailnetDialer = dials
	var notices []string
	cfg.Notify = func(msg string) { notices = append(notices, msg); cancel() }
	if err := RunContinuous(ctx, cfg); err != context.Canceled || unreachable.calls.Load() != 1 ||
		dials.attempts.Load() != 1 || dials.failed.Load() != 1 || dials.timeout.Load() != wantTimeouts {
		t.Fatal("expected exactly one failed dial to the bound private destination")
	}
	if len(notices) != 1 || !strings.Contains(notices[0], "delayed") || strings.Contains(notices[0], cfg.Token.Value()) {
		t.Fatal("expected one redacted delay notice before registration")
	}
	_, batch, err := testOutbox(t, cfg).first(t.Context(), time.Now())
	if err != nil || batch == nil || batch.IdempotencyKey.Sequence != 1 ||
		batch.TargetNamespaceKey != cfg.Namespace.Key() || batch.Node.LatestDiagnostic == nil {
		t.Fatal("first snapshot not retained for the original target after dial failure")
	}
}

func TestContinuousOptInStopOnRejection(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   error
	}{
		{401, ErrAuthorizationRejected}, {403, ErrAuthorizationRejected},
		{409, ErrDeliveryRejected}, {400, ErrDeliveryRejected},
		{408, context.Canceled}, {429, context.Canceled}, {503, context.Canceled},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			cfg, _ := continuousFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var registrations atomic.Int32
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/agents/register" {
					t.Error("sent data despite a registration refusal")
				}
				registrations.Add(1)
				http.Error(w, "not-for-ui", tc.status)
			}))
			defer ts.Close()
			cfg.Policy.TailnetDialer = loopDial(ts.Listener.Addr().String())
			trackTestDials(t, &cfg)
			cfg.StopOnRejection = true
			var notice string
			cfg.Notify = func(msg string) { notice = msg; cancel() }
			cfg.Acknowledged = func(string) { t.Error("rejected batch acknowledged") }
			err := RunContinuous(ctx, cfg)
			if !errors.Is(err, tc.want) || registrations.Load() != 1 || strings.Contains(err.Error()+notice, "not-for-ui") {
				t.Fatalf("wrong rejection (status=%d error=%T canceled=%t registrations=%d)", tc.status, err, errors.Is(err, context.Canceled), registrations.Load())
			}
			if tc.want == context.Canceled && !strings.Contains(notice, "delayed") || tc.want != context.Canceled && notice != "" {
				t.Fatal("terminal and transient errors conflated")
			}
			if _, b, err := testOutbox(t, cfg).first(t.Context(), time.Now()); err != nil || b == nil {
				t.Fatal("rejected batch lost")
			}
		})
	}
}

func TestContinuousRejectionAndBackoff(t *testing.T) {
	for _, status := range []int{401, 403, 409, 429, 503} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			cfg, _ := continuousFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var registrations atomic.Int32
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/agents/register" {
					t.Error("sent data after registration rejection")
				}
				registrations.Add(1)
				w.Header().Set("Retry-After", "60")
				http.Error(w, "synthetic-private-marker", status)
			}))
			defer ts.Close()
			cfg.Policy.TailnetDialer = loopDial(ts.Listener.Addr().String())
			dials := trackTestDials(t, &cfg)
			var notice string
			cfg.Notify = func(msg string) { notice = msg; cancel() }
			if err := RunContinuous(ctx, cfg); err != context.Canceled || registrations.Load() != 1 ||
				dials.attempts.Load() != 1 || dials.failed.Load() != 0 {
				t.Fatalf("expected one registration and HTTP %d (dials=%d failed=%d timeouts=%d registrations=%d canceled=%t)",
					status, dials.attempts.Load(), dials.failed.Load(), dials.timeout.Load(), registrations.Load(), err == context.Canceled)
			}
			want := "paused"
			if status == 429 || status >= 500 {
				want = "delayed"
			}
			if !strings.Contains(notice, want) || strings.Contains(notice, cfg.Token.Value()) {
				t.Fatal("unexpected status or sensitive error exposed")
			}
			if _, b, err := testOutbox(t, cfg).first(t.Context(), time.Now()); err != nil || b == nil {
				t.Fatal("queue acknowledgement before successful upload")
			}
		})
	}
	if delay, _ := retryDelay(&sdk.UploadError{StatusCode: 429, RetryAfter: time.Minute}, 0); delay != time.Minute {
		t.Fatal("did not honor Retry-After")
	}
	for _, n := range []int{0, 1, 2, 6, 50} {
		base := time.Second << min(n, 6)
		if delay, _ := retryDelay(errors.New("private-marker"), n); delay < base || delay >= 2*base {
			t.Fatalf("backoff outside expected range at failure %d", n)
		}
	}
}

func TestContinuousRejectsUnsafeTargetsAndStaleSamples(t *testing.T) {
	cfg, node := continuousFixture(t)
	for _, change := range []func(*ContinuousConfig){
		func(c *ContinuousConfig) { c.Policy.ServerTailnetIP = "100.64.0.3" },
		func(c *ContinuousConfig) { c.Policy.ServerTailnetIP = "198.18.0.1" },
		func(c *ContinuousConfig) { c.Policy.VerifyTailnetPeer = nil },
		func(c *ContinuousConfig) { c.Policy.TailnetDialer = nil },
		func(c *ContinuousConfig) { c.Policy.TransportMode = protocol.TransportModeTunnelPublicFallback },
		func(c *ContinuousConfig) { c.Policy.ExpectedServerNodeID = "other" },
		func(c *ContinuousConfig) { c.Policy.AllowTailnetHTTP = false },
		func(c *ContinuousConfig) { c.Token.Clear() },
	} {
		bad := cfg
		change(&bad)
		if bad.valid() {
			t.Fatal("unsafe target accepted")
		}
	}
	q := testOutbox(t, cfg)
	s := newSampler()
	var notice string
	cfg.Notify = func(msg string) { notice = msg }
	node.Binding.TailnetID = "other"
	cfg.Collect = func(context.Context) (protocol.NodeSnapshot, error) { return node, nil }
	if err := s.sample(t.Context(), q, &cfg); err != nil || !strings.Contains(notice, "gap") {
		t.Fatal("stale identity failed to create a sampling gap")
	}
	if _, b, err := q.first(t.Context(), time.Now()); err != nil || b != nil {
		t.Fatal("cross-Tailnet snapshot persisted")
	}
	node.Binding.TailnetID = "tn"
	if err := s.sample(t.Context(), q, &cfg); err != nil {
		t.Fatal(err)
	}
	_, b, err := q.first(t.Context(), time.Now())
	if err != nil || b == nil || b.Node.LatestDiagnostic.OfflineCacheStatus != protocol.OfflineCacheDegradedDropped {
		t.Fatal("missing explicit gap in next valid sample")
	}
}
