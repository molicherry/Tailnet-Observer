package sdk

import (
	"compress/gzip"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

type mockInjector struct {
	mu       sync.Mutex
	observer MagicSockObserver
	detached bool
	polled   []RawPeerTrafficCounters
}

func TestProbePreviewAndLongWindow(t *testing.T) {
	clk := protocol.NewFakeClock(time.Unix(1000000, 0))
	g := NewProbeGovernance(ProbeGovernancePolicy{InitialMode: protocol.ProbeModeAdaptive, Clock: clk, PeerCooldown: 5 * time.Minute, AdaptiveWindow: time.Hour, AdaptiveMaxProbesPerWindow: 2, SurveyWindow: time.Minute, SurveyMaxProbesPerWindow: 3})
	for range 12 {
		if !g.CheckProbe("a", false).Allowed {
			t.Fatal("preview consumed a slot")
		}
	}
	var wg sync.WaitGroup
	var count atomic.Int32
	for range 20 {
		wg.Go(func() {
			if g.CheckProbe("a", false).Allowed && g.AllowProbe("a", false).Allowed {
				count.Add(1)
			}
		})
	}
	wg.Wait()
	if count.Load() != 1 || len(g.peerLastProbe) != 1 {
		t.Fatal("non-atomic charge")
	}
	clk.Advance(6 * time.Minute)
	if err := g.SetMode(protocol.ProbeModeSurvey); err != nil {
		t.Fatal(err)
	}
	if !g.AllowProbe("b", false).Allowed || len(g.peerLastProbe) != 1 {
		t.Fatal("expired peer retained")
	}
	if err := g.SetMode(protocol.ProbeModeAdaptive); err != nil {
		t.Fatal(err)
	}
	if g.CheckProbe("c", false).Allowed || g.AllowProbe("c", false).Allowed {
		t.Fatal("switching modes erased the long window")
	}
	clk.Advance(54 * time.Minute)
	if !g.AllowProbe("a", false).Allowed {
		t.Fatal("expired adaptive session still charged")
	}
}

func (m *mockInjector) AttachMagicSockObserver(obs MagicSockObserver) (func(), error) {
	m.mu.Lock()
	m.observer = obs
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		m.detached = true
		m.mu.Unlock()
	}, nil
}

func (m *mockInjector) PollPeerSnapshot(ctx context.Context) ([]RawPeerTrafficCounters, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]RawPeerTrafficCounters, len(m.polled))
	copy(out, m.polled)
	return out, nil
}

func testBinding() protocol.TailnetBinding {
	return protocol.TailnetBinding{
		ControlURL:  "https://controlplane.tailscale.com",
		TailnetID:   "tn-test",
		NodeID:      "node-local",
		TailnetIPv4: "100.64.0.2",
	}
}

func TestCoreObserverAdapterNonBlockingAndUnderlay(t *testing.T) {
	t.Parallel()

	fc := protocol.NewFakeClock(time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC))
	q, err := NewBoundedQueue(QueueConfig{
		NamespaceKey:   "ns-adapter",
		MemoryCapacity: 16,
		Clock:          fc,
	})
	if err != nil {
		t.Fatalf("NewBoundedQueue failed: %v", err)
	}
	inj := &mockInjector{
		polled: []RawPeerTrafficCounters{
			{
				PeerNodeID: "peer-polled",
				Path:       OverlayPathDirectIPv6,
				Observed:   false, // unknown/unobserved flag must survive
			},
		},
	}
	adapter, err := NewCoreObserverAdapter(CoreAdapterConfig{
		Binding:        testBinding(),
		Hostname:       "host-a",
		OS:             "linux",
		AgentMode:      protocol.AgentModeEmbedded,
		ProbeMode:      protocol.ProbeModePassive,
		BootGeneration: 1,
		Clock:          fc,
		Queue:          q,
		Injector:       inj,
	})
	if err != nil {
		t.Fatalf("NewCoreObserverAdapter failed: %v", err)
	}

	caps, err := adapter.Capabilities(context.Background())
	if err != nil || !caps.CanReadUnderlay || !caps.SupportsInboundForward {
		t.Fatalf("unexpected capabilities: %+v (%v)", caps, err)
	}

	// Register a tiny full subscriber channel; emitter must NEVER block.
	subCtx, cancelSub := context.WithCancel(context.Background())
	subCh := make(chan protocol.Event, 1)
	var subDone sync.WaitGroup
	subDone.Add(1)
	go func() {
		defer subDone.Done()
		if err := adapter.SubscribeEvents(subCtx, subCh); err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("SubscribeEvents: %v", err)
		}
	}()

	// Let SubscribeEvents register.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		adapter.mu.Lock()
		n := len(adapter.subscribers)
		adapter.mu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}

	// Emit multiple transitions without draining subCh -> drops without deadlocking.
	rtt := 12.5
	adapter.OnPathTransition(RawPathTransitionEvent{
		PeerNodeID:   "peer-1",
		PreviousPath: OverlayPathUnknown,
		CurrentPath:  OverlayPathDirectIPv4,
		RTTMs:        &rtt,
		ReasonCode:   "bearer=tskey-auth-leaked",
	})
	adapter.OnPathTransition(RawPathTransitionEvent{
		PeerNodeID:   "peer-1",
		PreviousPath: OverlayPathDirectIPv4,
		CurrentPath:  OverlayPathDERP,
		DERPRegionID: 900,
	})
	adapter.OnPathTransition(RawPathTransitionEvent{
		PeerNodeID:   "peer-1",
		PreviousPath: OverlayPathDERP,
		CurrentPath:  OverlayPathDirectIPv4,
	})

	if adapter.SubscriberDroppedCount() < 2 {
		t.Fatalf("expected non-blocking drops on unconsumed subscriber channel, got %d", adapter.SubscriberDroppedCount())
	}

	// Underlay SystemDial wrapper & T78 cause upgrade.
	wrappedDial := WrapSystemDial(UnderlayDialBinding{
		Base: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c1, c2 := net.Pipe()
			if err := c2.Close(); err != nil {
				return nil, err
			}
			return c1, nil
		},
		Recorder:     adapter,
		Clock:        fc,
		DefaultCause: protocol.ArbitrationCauseUnderlayConnect,
		BypassProxy:  true,
	})
	conn, err := wrappedDial(context.Background(), "tcp", "203.0.113.5:443")
	if err != nil {
		t.Fatalf("wrappedDial failed: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("close wrapped conn: %v", err)
	}

	// Verify WrapSystemDial nil base safety.
	nilDial := WrapSystemDial(UnderlayDialBinding{})
	if _, err := nilDial(context.Background(), "tcp", "1.1.1.1:443"); !errors.Is(err, ErrNilSystemDial) {
		t.Fatalf("expected ErrNilSystemDial, got %v", err)
	}

	// Upgrade cause via overlay_handshake on fixed DialID.
	adapter.RecordUnderlayDial(UnderlayDialRecordInput{
		DialID:     "fixed-1",
		TargetAddr: "203.0.113.6:443",
		Network:    "tcp",
		Cause:      protocol.ArbitrationCauseUnderlayConnect,
	})
	adapter.RecordUnderlayDial(UnderlayDialRecordInput{
		DialID:     "fixed-1",
		TargetAddr: "203.0.113.6:443",
		Network:    "tcp",
		Cause:      protocol.ArbitrationCauseOverlayHandshake,
	})

	// Cumulative counters + reset without underflow.
	adapter.OnPeerTraffic(RawPeerTrafficCounters{
		PeerNodeID: "peer-1", Path: OverlayPathPeerRelayIPv4,
		TxBytes: 500, RxBytes: 800, TxPackets: 5, RxPackets: 8, Observed: true,
	})
	adapter.OnPeerTraffic(RawPeerTrafficCounters{
		PeerNodeID: "peer-1", Path: OverlayPathDirectIPv4,
		TxBytes: 120, RxBytes: 50, TxPackets: 2, RxPackets: 1, Observed: true,
	})

	snap, err := adapter.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snap.Peers) != 2 {
		t.Fatalf("expected 2 tracked peers, got %d", len(snap.Peers))
	}
	// Verify peer-polled kept Observed=false and RTTMs=nil honestly.
	for _, p := range snap.Peers {
		if p.PeerNodeID == "peer-polled" && (p.Observed || p.RTTMs != nil) {
			t.Fatalf("unobserved peer fabricated data: %+v", p)
		}
	}

	batched := q.PeekBatch(10)
	if len(batched) != 3 {
		t.Fatalf("expected 3 enqueued events, got %d", len(batched))
	}
	if strings.Contains(batched[0].ReasonCode, "tskey-auth-leaked") {
		t.Fatalf("adapter leaked secret into ReasonCode: %q", batched[0].ReasonCode)
	}

	cancelSub()
	subDone.Wait()
	adapter.Close()
	if !inj.detached {
		t.Fatal("expected Close() to detach injector observer")
	}
}

func TestBoundedQueuePrioritySpoolAndIsolation(t *testing.T) {
	t.Parallel()

	fc := protocol.NewFakeClock(time.Date(2026, 12, 11, 13, 0, 0, 0, time.UTC))
	spoolPath := filepath.Join(t.TempDir(), "sub", "telemetry.spool")

	q, err := NewBoundedQueue(QueueConfig{
		NamespaceKey:    "ns-alpha",
		MemoryCapacity:  3,
		DiskSpoolPath:   spoolPath,
		MaxDiskBytes:    8192,
		MaxRetentionAge: time.Hour,
		Clock:           fc,
	})
	if err != nil {
		t.Fatalf("NewBoundedQueue failed: %v", err)
	}

	makeEv := func(seq uint64, sev protocol.Severity, msg string) protocol.Event {
		return protocol.Event{
			SchemaVersion:     protocol.CurrentSchemaVersion,
			TailnetID:         "tn-1",
			InstanceID:        "inst-1",
			SessionID:         "sess-1",
			Sequence:          seq,
			ObservedAt:        fc.Now(),
			MonotonicOffsetNS: int64(seq),
			SourceNodeID:      "node-1",
			Event:             protocol.EventPathChanged,
			Severity:          sev,
			Source:            protocol.SourceObserved,
			Confidence:        protocol.ConfidenceHigh,
			Message:           msg,
		}
	}

	// Fill with debug, info, critical, then push error -> lowest priority (debug) gets evicted!
	q.Enqueue(makeEv(1, protocol.SeverityDebug, "d1"))
	q.Enqueue(makeEv(2, protocol.SeverityInfo, "i2"))
	q.Enqueue(makeEv(3, protocol.SeverityCritical, "c3"))
	res := q.Enqueue(makeEv(4, protocol.SeverityError, "e4"))
	if !res.Accepted || !res.Evicted || res.EvictedSeq != 1 {
		t.Fatalf("expected seq 1 debug event evicted, got %+v", res)
	}

	// Push lower priority debug into queue whose min is info -> rejected directly!
	resLow := q.Enqueue(makeEv(5, protocol.SeverityDebug, "d5"))
	if resLow.Accepted || !resLow.Rejected {
		t.Fatalf("expected low priority event dropped on backpressure, got %+v", resLow)
	}

	if err := q.FlushToDisk(); err != nil {
		t.Fatalf("FlushToDisk failed: %v", err)
	}
	spool, err := os.Open(spoolPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(checkSpoolPermissions(spool), spool.Close()); err != nil {
		t.Fatalf("expected owner-only spool: %v", err)
	}

	// Inject corrupted line + foreign-namespace line into disk spool before recovery.
	foreignLine, _ := json.Marshal(spoolLine{
		NamespaceKey: "ns-foreign-evil",
		Seq:          999,
		EnqueuedAt:   fc.Now(),
		Event:        makeEv(999, protocol.SeverityCritical, "foreign_secret_payload"),
	})
	f, err := os.OpenFile(spoolPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open spool for append failed: %v", err)
	}
	if _, err := f.WriteString("{corrupted-json\n"); err != nil {
		t.Fatalf("append corrupted line: %v", err)
	}
	if _, err := f.Write(append(foreignLine, '\n')); err != nil {
		t.Fatalf("append foreign line: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close spool: %v", err)
	}

	q2, err := NewBoundedQueue(QueueConfig{
		NamespaceKey:    "ns-alpha",
		MemoryCapacity:  8,
		DiskSpoolPath:   spoolPath,
		MaxDiskBytes:    8192,
		MaxRetentionAge: time.Hour,
		Clock:           fc,
	})
	if err != nil {
		t.Fatalf("NewBoundedQueue q2 failed: %v", err)
	}
	loadRes, err := q2.LoadFromDisk()
	if err != nil {
		t.Fatalf("LoadFromDisk failed: %v", err)
	}
	if loadRes.Loaded != 3 || loadRes.CorruptedSkipped != 1 || loadRes.ForeignNamespaceRejected != 1 {
		t.Fatalf("unexpected SpoolLoadResult: %+v", loadRes)
	}

	// Verify foreign event did NOT enter q2.
	for _, ev := range q2.PeekBatch(10) {
		if ev.Sequence == 999 || strings.Contains(ev.Message, "foreign") {
			t.Fatalf("foreign namespace event leaked into queue: %+v", ev)
		}
	}

	if acked := q2.AckThrough(3); acked != 2 { // seq 2 and 3; seq 4 stays
		t.Fatalf("expected 2 acked events (seq 2, 3), got %d", acked)
	}
	dropEvents := q.DrainPendingDropEvents("node-1", "tn-1", "inst-1", "sess-1")
	if len(dropEvents) != 1 || dropEvents[0].Event != protocol.EventTelemetryDropped {
		t.Fatalf("expected synthetic telemetry.dropped summary event, got %+v", dropEvents)
	}

	// Concurrent background flusher race test + Seal/Purge.
	bgSpool := filepath.Join(t.TempDir(), "bg.spool")
	qBg, err := NewBoundedQueue(QueueConfig{
		NamespaceKey:   "ns-bg",
		MemoryCapacity: 64,
		DiskSpoolPath:  bgSpool,
		EnableBgFlush:  true,
		FlushInterval:  10 * time.Millisecond,
		Clock:          fc,
	})
	if err != nil {
		t.Fatalf("qBg failed: %v", err)
	}
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 1; i <= 30; i++ {
				qBg.Enqueue(makeEv(uint64(id*100+i), protocol.SeverityInfo, "bg"))
				if i%10 == 0 {
					_ = qBg.PeekBatch(5)
					_ = qBg.Stats()
				}
			}
		}(g)
	}
	wg.Wait()
	if err := qBg.FlushToDisk(); err != nil {
		t.Fatalf("FlushToDisk: %v", err)
	}
	qBg.Seal()
	if r := qBg.Enqueue(makeEv(9999, protocol.SeverityCritical, "after-seal")); !r.Rejected {
		t.Fatalf("expected enqueue after Seal to be rejected, got %+v", r)
	}
	if err := qBg.PurgeDiskSpool(); err != nil {
		t.Fatalf("PurgeDiskSpool failed: %v", err)
	}
	if _, err := os.Stat(bgSpool); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected purged spool removed, err=%v", err)
	}
}

type funcDialer func(ctx context.Context, network, addr string) (net.Conn, error)

func (f funcDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return f(ctx, network, addr)
}

func TestDialerSchemeAAndCServerTailnetIPAndFallback(t *testing.T) {
	t.Parallel()

	// Build a local plain HTTP mock server representing a Tailnet peer over mock TailnetDialer.
	var lastHost atomic.Value
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastHost.Store(r.Host)
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "http://100.64.0.10/other", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write([]byte(`{"schema_version":1}`)); err != nil {
			t.Errorf("write response: %v", err)
		}
	}))
	defer httpSrv.Close()
	realAddr := strings.TrimPrefix(httpSrv.URL, "http://")

	// 1. Scheme A requires AllowTailnetHTTP=true & verified Tailnet IP.
	if _, err := NewVerifiedHTTPClient(DialPolicyConfig{
		ServerBaseURL: "http://100.64.0.10:8080",
	}); !errors.Is(err, ErrUntrustedTransport) {
		t.Fatalf("expected ErrUntrustedTransport when AllowTailnetHTTP=false, got %v", err)
	}
	if _, err := NewVerifiedHTTPClient(DialPolicyConfig{
		ServerBaseURL:    "http://192.168.1.20:8080",
		AllowTailnetHTTP: true,
	}); !errors.Is(err, ErrUntrustedTransport) {
		t.Fatalf("expected ErrUntrustedTransport on LAN HTTP, got %v", err)
	}
	if _, err := NewVerifiedHTTPClient(DialPolicyConfig{
		ServerBaseURL:   "https://observer.example.com",
		ServerTailnetIP: "198.18.0.5",
	}); !errors.Is(err, protocol.ErrFakeIPForbidden) {
		t.Fatalf("expected FakeIP rejection, got %v", err)
	}

	var dialedAddr atomic.Value
	clientA, err := NewVerifiedHTTPClient(DialPolicyConfig{
		TransportMode:        protocol.TransportModeSchemeATailnetHTTP,
		ServerBaseURL:        "http://100.64.0.10:8080",
		AllowTailnetHTTP:     true,
		ExpectedServerNodeID: "srv-node-1",
		TailnetDialer: funcDialer(func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialedAddr.Store(addr)
			return (&net.Dialer{}).DialContext(ctx, network, realAddr)
		}),
		VerifyTailnetPeer: func(ctx context.Context, ip netip.Addr, expected string) error {
			if ip.String() != "100.64.0.10" || expected != "srv-node-1" {
				return errors.New("wrong peer")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewVerifiedHTTPClient Scheme A failed: %v", err)
	}
	resp, err := clientA.HTTPClient.Get(clientA.BaseURL.String() + "/ok")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("Scheme A request failed: %v %v", resp, err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatalf("close body: %v", err)
	}
	if dialedAddr.Load().(string) != "100.64.0.10:8080" {
		t.Fatalf("expected dial to tailnet IP 100.64.0.10:8080, got %v", dialedAddr.Load())
	}

	// Verify redirect blocked.
	if _, err := clientA.HTTPClient.Get(clientA.BaseURL.String() + "/redirect"); !errors.Is(err, ErrRedirectBlocked) {
		t.Fatalf("expected ErrRedirectBlocked, got %v", err)
	}

	// Verify anti-downgrade host drift rejection.
	if _, err := clientA.HTTPClient.Get("http://evil.example.com:8080/ok"); !errors.Is(err, ErrUntrustedTransport) {
		t.Fatalf("expected host drift ErrUntrustedTransport, got %v", err)
	}

	// 2. FallbackController AT13 tests.
	if _, err := NewFallbackController(FallbackPolicy{
		Enabled:             true,
		AuthorizedPublicURL: "http://public.example.com",
		HasBoundCredential:  true,
	}); !errors.Is(err, ErrUntrustedTransport) {
		t.Fatalf("expected plaintext fallback URL rejected, got %v", err)
	}

	fcCtrl, err := NewFallbackController(FallbackPolicy{
		Enabled:                       true,
		AuthorizedPublicURL:           "https://public.example.com",
		HasBoundCredential:            true,
		MaxConsecutiveTailnetFailures: 2,
	})
	if err != nil {
		t.Fatalf("NewFallbackController failed: %v", err)
	}
	// 401/403 NEVER trigger fallback.
	if dec := fcCtrl.RecordTailnetFailure(FailureAuthRejected); dec.SwitchedToFallback || dec.Channel != ChannelVerifiedTailnet {
		t.Fatalf("401/403 must never trigger fallback: %+v", dec)
	}
	// Network unreachable reaches threshold -> public fallback, then immediate recovery.
	fcCtrl.RecordTailnetFailure(FailureNetworkUnreach)
	dec2 := fcCtrl.RecordTailnetFailure(FailureNetworkUnreach)
	if !dec2.SwitchedToFallback || fcCtrl.ActiveChannel() != ChannelAuthorizedPublicFallback {
		t.Fatalf("expected switch to authorized fallback after threshold: %+v", dec2)
	}
	fcCtrl.RecordTailnetRecovered()
	if fcCtrl.ActiveChannel() != ChannelVerifiedTailnet {
		t.Fatal("expected immediate switch back to tailnet upon recovery")
	}
}

func TestSchemeCTLSDirectDialHTTPUploaderProbeGovernanceAndTargetIsolation(t *testing.T) {
	t.Parallel()

	fc := protocol.NewFakeClock(time.Date(2026, 12, 11, 14, 0, 0, 0, time.UTC))
	var modeStatus atomic.Int32
	modeStatus.Store(200)
	var sawHost atomic.Value
	var sawGzip atomic.Bool

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawHost.Store(r.Host)
		var bodyReader io.Reader = r.Body
		if r.Header.Get("Content-Encoding") == "gzip" {
			sawGzip.Store(true)
			gz, gErr := gzip.NewReader(r.Body)
			if gErr != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			defer func() {
				if err := gz.Close(); err != nil {
					t.Errorf("close gzip reader: %v", err)
				}
			}()
			bodyReader = gz
		}
		batch, err := protocol.DecodeBatchJSON(bodyReader)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			if _, wErr := w.Write([]byte(err.Error())); wErr != nil {
				t.Errorf("write error response: %v", wErr)
			}
			return
		}

		status := int(modeStatus.Load())
		if status != 200 {
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(status)
			if _, wErr := w.Write([]byte("synthetic-business-body Authorization: Bearer obs_agent_leak_in_resp")); wErr != nil {
				t.Errorf("write error response: %v", wErr)
			}
			return
		}
		fc.Advance(10 * time.Millisecond)
		t2 := fc.Now().Add(500 * time.Millisecond)
		fc.Advance(5 * time.Millisecond)
		t3 := fc.Now().Add(500 * time.Millisecond)
		fc.Advance(10 * time.Millisecond)
		ack := protocol.BatchAck{
			SchemaVersion:   protocol.CurrentSchemaVersion,
			BatchID:         batch.BatchID,
			IdempotencyKey:  batch.IdempotencyKey,
			AcceptedCount:   len(batch.Events),
			AckedThroughSeq: batch.Events[len(batch.Events)-1].Sequence,
			ClockExchange: &protocol.ClockExchangeWire{
				T1: batch.ClockExchange.T1,
				T2: t2,
				T3: t3,
			},
		}
		w.WriteHeader(http.StatusAccepted)
		if err := json.NewEncoder(w).Encode(ack); err != nil {
			t.Errorf("encode ack: %v", err)
		}
	}))
	srv.StartTLS()
	defer srv.Close()

	srvPool := x509.NewCertPool()
	srvPool.AddCert(srv.Certificate())
	realTLSAddr := srv.Listener.Addr().String()
	_, port, _ := net.SplitHostPort(realTLSAddr)

	// Dial https://example.com:<port> directly to ServerTailnetIP 100.64.0.55 preserving SNI="example.com"!
	var dialedTailnetTarget atomic.Value
	dialCfg := DialPolicyConfig{
		TransportMode:        protocol.TransportModeSchemeCPublicDomainHTTPS,
		ServerBaseURL:        "https://example.com:" + port,
		ServerTailnetIP:      "100.64.0.55",
		ExpectedServerNodeID: "srv-tls-1",
		RootCAs:              srvPool,
		VerifyTailnetPeer: func(ctx context.Context, ip netip.Addr, expected string) error {
			if ip != netip.MustParseAddr("100.64.0.55") || expected != "srv-tls-1" {
				return fmt.Errorf("unexpected peer %s / %q", ip, expected)
			}
			return nil
		},
		TailnetDialer: funcDialer(func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialedTailnetTarget.Store(addr)
			return (&net.Dialer{}).DialContext(ctx, network, realTLSAddr)
		}),
	}

	est := protocol.NewClockEstimator(fc, protocol.DefaultClockConfig())
	client := NewTargetIsolatedClient(TargetClientOptions{
		Clock:          fc,
		ClockEstimator: est,
		PurgeOldSpool:  true,
	})
	defer func() {
		if err := client.Close(); err != nil {
			t.Errorf("client.Close: %v", err)
		}
	}()

	nsA := protocol.NamespaceBinding{
		ServerNodeID: "srv-a", TailnetID: "tn-a", LocalNodeID: "node-1", InstanceID: "inst-1", ServerURL: dialCfg.ServerBaseURL,
	}
	spoolA := filepath.Join(t.TempDir(), "spoolA.jsonl")
	ctxA, epoch1, err := client.SwitchTarget(
		context.Background(),
		nsA,
		protocol.CredentialInput{Token: protocol.NewSecretString("obs_agent_secret_target_A")},
		dialCfg,
		QueueConfig{MemoryCapacity: 16, DiskSpoolPath: spoolA},
		true, // useGzip
		nil,
	)
	if err != nil || epoch1 != 1 {
		t.Fatalf("SwitchTarget A failed: ep=%d err=%v", epoch1, err)
	}

	nodeSnap := protocol.NodeSnapshot{
		Binding:   testBinding(),
		AgentMode: protocol.AgentModeEmbedded,
		ProbeMode: protocol.ProbeModePassive,
	}
	ev1 := protocol.Event{
		SchemaVersion:     protocol.CurrentSchemaVersion,
		TailnetID:         "tn-test",
		InstanceID:        "inst-1",
		SessionID:         "epoch-1",
		Sequence:          1,
		ObservedAt:        fc.Now(),
		MonotonicOffsetNS: 100,
		SourceNodeID:      "node-local",
		Event:             protocol.EventPathChanged,
		Severity:          protocol.SeverityInfo,
		Source:            protocol.SourceObserved,
		Confidence:        protocol.ConfidenceHigh,
		Message:           "secret token obs_agent_in_event",
	}
	if _, err := client.EnqueueActive(ev1); err != nil {
		t.Fatalf("EnqueueActive failed: %v", err)
	}

	ack, err := client.FlushNextBatch(context.Background(), nodeSnap, 10)
	if err != nil || ack.AckedThroughSeq != 1 {
		t.Fatalf("FlushNextBatch failed: %+v (%v)", ack, err)
	}
	if !sawGzip.Load() {
		t.Fatal("expected gzip payload")
	}
	if got := dialedTailnetTarget.Load().(string); got != "100.64.0.55:"+port {
		t.Fatalf("expected direct dial to ServerTailnetIP 100.64.0.55:%s, got %s", port, got)
	}
	if gotHost := sawHost.Load().(string); gotHost != "example.com:"+port {
		t.Fatalf("expected preserved Host example.com:%s, got %s", port, gotHost)
	}
	if !est.Estimate().HasEstimate {
		t.Fatal("expected T77 clock estimator updated from BatchAck ClockExchange")
	}

	// Test 401/409/429 upload errors and redaction.
	ev2 := ev1
	ev2.Sequence = 2
	if _, err := client.EnqueueActive(ev2); err != nil {
		t.Fatalf("EnqueueActive(ev2): %v", err)
	}

	modeStatus.Store(http.StatusUnauthorized)
	_, err = client.FlushNextBatch(context.Background(), nodeSnap, 10)
	var uErr *UploadError
	if !errors.As(err, &uErr) || uErr.Kind != FailureAuthRejected {
		t.Fatalf("expected FailureAuthRejected on 401, got %v", err)
	}
	if strings.Contains(err.Error(), "obs_agent_leak_in_resp") || strings.Contains(err.Error(), "synthetic-business-body") {
		t.Fatalf("401 error leaked response token: %v", err)
	}

	modeStatus.Store(http.StatusTooManyRequests)
	_, err = client.FlushNextBatch(context.Background(), nodeSnap, 10)
	if !errors.As(err, &uErr) || uErr.Kind != FailureServerTransient || uErr.RetryAfter != 5*time.Second || strings.Contains(err.Error(), "synthetic-business-body") {
		t.Fatalf("expected 429 FailureServerTransient with Retry-After=5s, got %v", err)
	}

	modeStatus.Store(http.StatusConflict)
	_, err = client.FlushNextBatch(context.Background(), nodeSnap, 10)
	if !errors.As(err, &uErr) || uErr.Kind != FailureConflict || strings.Contains(err.Error(), "synthetic-business-body") {
		t.Fatalf("expected 409 FailureConflict, got %v", err)
	}

	// Enqueue one pending item in Target A, then SwitchTarget -> Target B.
	ev3 := ev1
	ev3.Sequence = 3
	if _, err := client.EnqueueActive(ev3); err != nil {
		t.Fatalf("EnqueueActive(ev3): %v", err)
	}

	modeStatus.Store(http.StatusOK)
	nsB := protocol.NamespaceBinding{
		ServerNodeID: "srv-b", TailnetID: "tn-b", LocalNodeID: "node-1", InstanceID: "inst-1", ServerURL: dialCfg.ServerBaseURL,
	}
	resolvedRef := false
	ctxB, epoch2, err := client.SwitchTarget(
		context.Background(),
		nsB,
		protocol.CredentialInput{TokenRef: "keychain://observer/b"},
		dialCfg,
		QueueConfig{MemoryCapacity: 16},
		false,
		func(ctx context.Context, ref string) (protocol.SecretString, error) {
			resolvedRef = true
			return protocol.NewSecretString("obs_tok_from_ref"), nil
		},
	)
	if err != nil || epoch2 != 2 {
		t.Fatalf("SwitchTarget B failed: ep=%d err=%v", epoch2, err)
	}
	if ctxA.Err() == nil || ctxB.Err() != nil {
		t.Fatal("expected old target context canceled and new target context live")
	}
	nsKey, curEp, st, sealedCnt := client.ActiveStats()
	if curEp != 2 || nsKey != nsB.Key() || st.Depth != 0 || sealedCnt != 1 {
		t.Fatalf("unexpected ActiveStats after SwitchTarget: ep=%d depth=%d sealed=%d", curEp, st.Depth, sealedCnt)
	}
	// Upload in Target B verifies token_ref callback works and Target A event did NOT cross.
	evB := ev1
	evB.Sequence = 10
	if _, err := client.EnqueueActive(evB); err != nil {
		t.Fatalf("EnqueueActive(evB): %v", err)
	}
	ackB, err := client.FlushNextBatch(context.Background(), nodeSnap, 10)
	if err != nil || !resolvedRef || ackB.AckedThroughSeq != 10 {
		t.Fatalf("Target B flush failed: err=%v resolved=%v ack=%+v", err, resolvedRef, ackB)
	}

	// Verify ProbeGovernance T79 / AT31 rules.
	gov := NewProbeGovernance(ProbeGovernancePolicy{
		InitialMode:                protocol.ProbeModePassive,
		PeerCooldown:               30 * time.Second,
		AdaptiveWindow:             time.Minute,
		AdaptiveMaxProbesPerWindow: 2,
		SurveyMaxDuration:          2 * time.Minute,
		Clock:                      fc,
	})
	if dec := gov.AllowProbe("peer-1", false); dec.Allowed {
		t.Fatalf("Passive mode must reject background probes: %+v", dec)
	}
	if dec := gov.AllowProbe("peer-1", true); !dec.Allowed {
		t.Fatalf("Passive mode must allow bounded manual probe: %+v", dec)
	}
	if dec := gov.AllowProbe("peer-1", true); dec.Allowed || dec.Reason != "peer_cooldown_active" {
		t.Fatalf("expected peer cooldown veto, got %+v", dec)
	}
	if err := gov.SetMode(protocol.ProbeModeSurvey); err != nil {
		t.Fatalf("SetMode(survey): %v", err)
	}
	if gov.EffectiveMode() != protocol.ProbeModeSurvey {
		t.Fatal("expected Survey mode active")
	}
	fc.Advance(3 * time.Minute)
	if gov.EffectiveMode() != protocol.ProbeModePassive {
		t.Fatalf("expected Survey TTL expiry auto-downgrade to Passive, got %v", gov.EffectiveMode())
	}
}

func TestDialerResolveHostQueueCloseAndAdaptiveGovernanceCoverage(t *testing.T) {
	t.Parallel()

	// 1. ResolveHost returning FakeIP must be blocked.
	fakeIPClient, err := NewVerifiedHTTPClient(DialPolicyConfig{
		TransportMode: protocol.TransportModeSchemeCPublicDomainHTTPS,
		ServerBaseURL: "https://observer.example.com",
		TailnetDialer: funcDialer(func(ctx context.Context, network, addr string) (net.Conn, error) {
			return nil, errors.New("should not dial FakeIP")
		}),
		ResolveHost: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("198.18.0.12")}, nil
		},
	})
	if err != nil {
		t.Fatalf("unexpected client build error: %v", err)
	}
	if _, err := fakeIPClient.HTTPClient.Get("https://observer.example.com/healthz"); !errors.Is(err, protocol.ErrFakeIPForbidden) {
		t.Fatalf("expected DNS FakeIP rejection, got %v", err)
	}

	// 2. ResolveHost returning non-Tailnet IP for verified Tailnet channel must fail.
	nonTailnetClient, err := NewVerifiedHTTPClient(DialPolicyConfig{
		TransportMode: protocol.TransportModeSchemeCPublicDomainHTTPS,
		ServerBaseURL: "https://observer.example.com",
		TailnetDialer: funcDialer(func(ctx context.Context, network, addr string) (net.Conn, error) {
			return nil, errors.New("should not dial non-Tailnet address")
		}),
		ResolveHost: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("203.0.113.50")}, nil
		},
	})
	if err != nil {
		t.Fatalf("unexpected client build error: %v", err)
	}
	if _, err := nonTailnetClient.HTTPClient.Get("https://observer.example.com/healthz"); !errors.Is(err, ErrUntrustedTransport) {
		t.Fatalf("expected non-Tailnet DNS IP rejection, got %v", err)
	}

	// 3. BoundedQueue Close() flushes unsealed events & Gaps() exposes drop history.
	fc := protocol.NewFakeClock(time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC))
	spoolPath := filepath.Join(t.TempDir(), "close.spool")
	q, err := NewBoundedQueue(QueueConfig{
		NamespaceKey:   "ns-close",
		MemoryCapacity: 2,
		DiskSpoolPath:  spoolPath,
		Clock:          fc,
	})
	if err != nil {
		t.Fatalf("NewBoundedQueue: %v", err)
	}
	for i := uint64(1); i <= 3; i++ {
		q.Enqueue(protocol.Event{
			SchemaVersion: protocol.CurrentSchemaVersion,
			TailnetID:     "tn",
			InstanceID:    "inst",
			SessionID:     "sess",
			Sequence:      i,
			ObservedAt:    fc.Now(),
			SourceNodeID:  "n1",
			Event:         protocol.EventPathChanged,
			Severity:      protocol.SeverityInfo,
			Source:        protocol.SourceObserved,
			Confidence:    protocol.ConfidenceHigh,
		})
	}
	if len(q.Gaps()) != 1 {
		t.Fatalf("expected 1 recorded gap, got %d", len(q.Gaps()))
	}
	if err := q.Close(); err != nil {
		t.Fatalf("BoundedQueue.Close failed: %v", err)
	}
	qReload, err := NewBoundedQueue(QueueConfig{
		NamespaceKey:   "ns-close",
		MemoryCapacity: 4,
		DiskSpoolPath:  spoolPath,
		Clock:          fc,
	})
	if err != nil {
		t.Fatalf("NewBoundedQueue reload: %v", err)
	}
	loadRes, err := qReload.LoadFromDisk()
	if err != nil || loadRes.Loaded != 2 {
		t.Fatalf("expected 2 flushed events reloaded after Close, got %+v (%v)", loadRes, err)
	}

	// 4. ProbeGovernance Adaptive window budget exhaustion.
	gov := NewProbeGovernance(ProbeGovernancePolicy{
		InitialMode:                protocol.ProbeModeAdaptive,
		PeerCooldown:               5 * time.Second,
		AdaptiveWindow:             time.Minute,
		AdaptiveMaxProbesPerWindow: 2,
		Clock:                      fc,
	})
	if d := gov.AllowProbe("peer-a", false); !d.Allowed {
		t.Fatalf("first adaptive probe should succeed: %+v", d)
	}
	if d := gov.AllowProbe("peer-b", false); !d.Allowed {
		t.Fatalf("second adaptive probe should succeed: %+v", d)
	}
	if d := gov.AllowProbe("peer-c", false); d.Allowed || d.Reason != "probe_window_budget_exhausted" {
		t.Fatalf("expected global adaptive window budget exhaustion, got %+v", d)
	}
	fc.Advance(61 * time.Second)
	if d := gov.AllowProbe("peer-c", false); !d.Allowed {
		t.Fatalf("expected window reset after 61s, got %+v", d)
	}
}

func TestPhase1AuditFailClosedSpoolTruncationAckClampAndScrub(t *testing.T) {
	t.Parallel()

	// 1. Verified Tailnet channel never falls back to the system dialer (AGENTS.md §3.2).
	if _, err := NewVerifiedHTTPClient(DialPolicyConfig{
		TransportMode: protocol.TransportModeSchemeCPublicDomainHTTPS,
		ServerBaseURL: "https://observer.example.com",
	}); !errors.Is(err, ErrInvalidDialPolicy) {
		t.Fatalf("expected ErrInvalidDialPolicy without TailnetDialer, got %v", err)
	}
	noopDialer := funcDialer(func(ctx context.Context, network, addr string) (net.Conn, error) {
		return nil, errors.New("unused")
	})
	if _, err := NewVerifiedHTTPClient(DialPolicyConfig{
		TransportMode:        protocol.TransportModeSchemeCPublicDomainHTTPS,
		ServerBaseURL:        "https://observer.example.com",
		ServerTailnetIP:      "100.64.0.55",
		ExpectedServerNodeID: "srv-1",
		TailnetDialer:        noopDialer,
	}); !errors.Is(err, ErrInvalidDialPolicy) {
		t.Fatalf("expected ErrInvalidDialPolicy for ExpectedServerNodeID without verifier, got %v", err)
	}

	// 2. Strictly increasing sequences; Close truncates acked spool and seals.
	fc := protocol.NewFakeClock(time.Date(2026, 12, 11, 18, 0, 0, 0, time.UTC))
	spoolPath := filepath.Join(t.TempDir(), "sub", "..", "audit.spool")
	mkEv := func(seq uint64) protocol.Event {
		return protocol.Event{
			SchemaVersion: protocol.CurrentSchemaVersion,
			TailnetID:     "tn",
			InstanceID:    "inst",
			SessionID:     "sess",
			Sequence:      seq,
			ObservedAt:    fc.Now(),
			SourceNodeID:  "n1",
			Event:         protocol.EventPathChanged,
			Severity:      protocol.SeverityInfo,
			Source:        protocol.SourceObserved,
			Confidence:    protocol.ConfidenceHigh,
		}
	}
	q, err := NewBoundedQueue(QueueConfig{NamespaceKey: "ns-audit", MemoryCapacity: 8, DiskSpoolPath: spoolPath, Clock: fc})
	if err != nil {
		t.Fatalf("NewBoundedQueue: %v", err)
	}
	if r := q.Enqueue(mkEv(5)); r.AssignedSeq != 5 {
		t.Fatalf("expected seq 5, got %+v", r)
	}
	if r := q.Enqueue(mkEv(3)); r.AssignedSeq != 6 {
		t.Fatalf("regressing sequence must be reassigned to 6, got %+v", r)
	}
	if r := q.Enqueue(mkEv(0)); r.AssignedSeq != 7 {
		t.Fatalf("zero sequence must be assigned 7, got %+v", r)
	}
	if err := q.FlushToDisk(); err != nil {
		t.Fatalf("FlushToDisk: %v", err)
	}
	if acked := q.AckThrough(7); acked != 3 {
		t.Fatalf("expected 3 acked, got %d", acked)
	}
	if err := q.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := q.Close(); err != nil {
		t.Fatalf("second Close must be a no-op: %v", err)
	}
	if r := q.Enqueue(mkEv(0)); !r.Rejected {
		t.Fatalf("Enqueue after Close must be rejected, got %+v", r)
	}
	if !q.Stats().Sealed {
		t.Fatal("Close must seal the queue")
	}
	qReload, err := NewBoundedQueue(QueueConfig{NamespaceKey: "ns-audit", DiskSpoolPath: spoolPath, Clock: fc})
	if err != nil {
		t.Fatalf("NewBoundedQueue reload: %v", err)
	}
	if res, err := qReload.LoadFromDisk(); err != nil || res.Loaded != 0 {
		t.Fatalf("acked events must not replay after Close: %+v (%v)", res, err)
	}

	// 3. Purged spool is never resurrected by a later Close.
	purgePath := filepath.Join(t.TempDir(), "purge.spool")
	qp, err := NewBoundedQueue(QueueConfig{NamespaceKey: "ns-purge", DiskSpoolPath: purgePath, Clock: fc})
	if err != nil {
		t.Fatalf("NewBoundedQueue purge: %v", err)
	}
	qp.Enqueue(mkEv(1))
	if err := qp.PurgeDiskSpool(); err != nil {
		t.Fatalf("PurgeDiskSpool: %v", err)
	}
	if err := qp.Close(); err != nil {
		t.Fatalf("Close after purge: %v", err)
	}
	if _, err := os.Stat(purgePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("purged spool must not be rewritten, stat err=%v", err)
	}

	// 4. Server over-acknowledgement is clamped to the batch max sequence.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		batch, err := protocol.DecodeBatchJSON(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
		if err := json.NewEncoder(w).Encode(protocol.BatchAck{
			SchemaVersion:   protocol.CurrentSchemaVersion,
			BatchID:         batch.BatchID,
			IdempotencyKey:  batch.IdempotencyKey,
			AcceptedCount:   len(batch.Events),
			AckedThroughSeq: 999,
		}); err != nil {
			t.Errorf("encode ack: %v", err)
		}
	}))
	defer srv.Close()
	realAddr := strings.TrimPrefix(srv.URL, "http://")
	dialCfg := DialPolicyConfig{
		TransportMode:    protocol.TransportModeSchemeATailnetHTTP,
		ServerBaseURL:    "http://100.64.0.10:8080",
		AllowTailnetHTTP: true,
		TailnetDialer: funcDialer(func(ctx context.Context, network, addr string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, realAddr)
		}),
	}
	est := protocol.NewClockEstimator(fc, protocol.DefaultClockConfig())
	if _, err := est.RecordExchange(protocol.ExchangeSample{
		T1: fc.Now(), T2: fc.Now().Add(5 * time.Millisecond), T3: fc.Now().Add(6 * time.Millisecond), T4: fc.Now().Add(10 * time.Millisecond),
	}); err != nil {
		t.Fatalf("seed estimator: %v", err)
	}
	client := NewTargetIsolatedClient(TargetClientOptions{Clock: fc, ClockEstimator: est})
	defer func() {
		if err := client.Close(); err != nil {
			t.Errorf("client.Close: %v", err)
		}
	}()
	ns := protocol.NamespaceBinding{
		ServerNodeID: "srv-a", TailnetID: "tn-a", LocalNodeID: "node-1", InstanceID: "inst-1", ServerURL: dialCfg.ServerBaseURL,
	}
	if _, _, err := client.SwitchTarget(context.Background(), ns,
		protocol.CredentialInput{Token: protocol.NewSecretString("obs_agent_audit_token")},
		dialCfg, QueueConfig{MemoryCapacity: 8}, false, nil); err != nil {
		t.Fatalf("SwitchTarget: %v", err)
	}
	if est.Estimate().HasEstimate {
		t.Fatal("SwitchTarget to a new namespace must reset the T77 estimator")
	}
	for _, seq := range []uint64{1, 2} {
		if _, err := client.EnqueueActive(mkEv(seq)); err != nil {
			t.Fatalf("EnqueueActive(%d): %v", seq, err)
		}
	}
	node := protocol.NodeSnapshot{Binding: testBinding(), AgentMode: protocol.AgentModeEmbedded, ProbeMode: protocol.ProbeModePassive}
	if _, err := client.FlushNextBatch(context.Background(), node, 1); err != nil {
		t.Fatalf("FlushNextBatch: %v", err)
	}
	if _, _, st, _ := client.ActiveStats(); st.Depth != 1 {
		t.Fatalf("over-ack must not retire un-uploaded events, depth=%d", st.Depth)
	}
	if client.LastTeardownError() != nil {
		t.Fatalf("unexpected teardown error: %v", client.LastTeardownError())
	}

	// 5. A scrubbed uploader can never send with old credentials.
	vc, err := NewVerifiedHTTPClient(dialCfg)
	if err != nil {
		t.Fatalf("NewVerifiedHTTPClient: %v", err)
	}
	up, err := NewHTTPUploader(HTTPUploaderConfig{
		Client:      vc,
		Credentials: protocol.CredentialInput{Token: protocol.NewSecretString("obs_agent_old_token")},
		Clock:       fc,
	})
	if err != nil {
		t.Fatalf("NewHTTPUploader: %v", err)
	}
	up.Scrub()
	if _, err := up.SendBatch(context.Background(), protocol.TelemetryBatch{}); !errors.Is(err, ErrUploaderScrubbed) {
		t.Fatalf("expected ErrUploaderScrubbed, got %v", err)
	}
	if up.ClockExchangeRejectCount() != 0 {
		t.Fatalf("unexpected clock reject count %d", up.ClockExchangeRejectCount())
	}
}
