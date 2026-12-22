package g07isolation

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestClockTwoWayExchangeAndInvalidRejection(t *testing.T) {
	base := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	clk := NewFakeClock(base)
	est := NewClockEstimator(clk, DefaultClockConfig())

	// Symmetric RTT = 20ms, true server-minus-client offset = +5000ms.
	m, err := est.RecordExchange(ExchangeSample{
		T1: base,
		T2: base.Add(5010 * time.Millisecond),
		T3: base.Add(5020 * time.Millisecond),
		T4: base.Add(30 * time.Millisecond),
	})
	if err != nil {
		t.Fatalf("expected valid sample, got err: %v", err)
	}
	clk.Set(base.Add(30 * time.Millisecond))
	if math.Abs(m.RTTMs-20.0) > 1e-6 || math.Abs(m.ClockOffsetMs-5000.0) > 1e-6 {
		t.Fatalf("unexpected measurement: %+v", m)
	}

	invalidCases := []struct {
		name   string
		sample ExchangeSample
	}{
		{
			name: "t3_before_t2",
			sample: ExchangeSample{
				T1: base,
				T2: base.Add(20 * time.Millisecond),
				T3: base.Add(10 * time.Millisecond),
				T4: base.Add(30 * time.Millisecond),
			},
		},
		{
			name: "t4_before_t1",
			sample: ExchangeSample{
				T1: base.Add(50 * time.Millisecond),
				T2: base.Add(60 * time.Millisecond),
				T3: base.Add(70 * time.Millisecond),
				T4: base.Add(40 * time.Millisecond),
			},
		},
		{
			name: "negative_rtt",
			sample: ExchangeSample{
				T1: base,
				T2: base.Add(10 * time.Millisecond),
				T3: base.Add(60 * time.Millisecond),
				T4: base.Add(30 * time.Millisecond),
			},
		},
		{
			name: "rtt_exceeds_max",
			sample: ExchangeSample{
				T1: base,
				T2: base.Add(10 * time.Millisecond),
				T3: base.Add(20 * time.Millisecond),
				T4: base.Add(90 * time.Second),
			},
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, rejErr := est.RecordExchange(tc.sample); rejErr == nil {
				t.Fatalf("expected error for invalid sample %s", tc.name)
			}
		})
	}

	if est.InvalidSampleCount() != uint64(len(invalidCases)) {
		t.Fatalf("got invalid count %d, want %d", est.InvalidSampleCount(), len(invalidCases))
	}
	got := est.Estimate()
	if !got.HasEstimate || math.Abs(got.ClockOffsetMs-5000.0) > 1e-6 {
		t.Fatalf("invalid samples polluted valid clock offset: %+v", got)
	}
}

func TestClockDriftAgingAndOfflineCatchupIsolation(t *testing.T) {
	base := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	clk := NewFakeClock(base)
	cfg := DefaultClockConfig()
	cfg.DriftPPM = 100.0
	cfg.UncertaintyWarningThreshold = 5 * time.Second
	est := NewClockEstimator(clk, cfg)

	_, err := est.RecordExchange(ExchangeSample{
		T1: base.Add(-20 * time.Millisecond),
		T2: base.Add(90 * time.Millisecond),
		T3: base.Add(90 * time.Millisecond),
		T4: base,
	})
	if err != nil {
		t.Fatalf("RecordExchange failed: %v", err)
	}

	initial := est.Estimate()
	if math.Abs(initial.ClockOffsetMs-100.0) > 1e-6 || math.Abs(initial.ClockUncertaintyMs-10.0) > 1e-6 {
		t.Fatalf("unexpected initial estimate: %+v", initial)
	}
	if initial.TimeQualityWarning {
		t.Fatalf("unexpected warning on fresh sample: %+v", initial)
	}

	// Advance deterministic clock by 24h without sleeping: 24h * 100ppm = 8640ms drift + 10ms = 8650ms.
	clk.Advance(24 * time.Hour)
	aged := est.Estimate()
	if math.Abs(aged.ClockUncertaintyMs-8650.0) > 1e-3 {
		t.Fatalf("expected aged uncertainty ~8650ms, got %.3f", aged.ClockUncertaintyMs)
	}
	if !aged.TimeQualityWarning {
		t.Fatalf("expected TimeQualityWarning when uncertainty exceeds 5000ms")
	}

	// Simulate 2-hour offline catch-up batch: observedAt is 2h before receivedAt.
	// Must record DeliveryDelayMs ~ 7,200,000ms without altering ClockOffsetMs or mutating observedAt.
	obsTime := clk.Now().Add(-2 * time.Hour)
	recvTime := clk.Now()
	eval := est.EvaluateEventTime(obsTime, recvTime, 42_000_000_000)
	if !eval.ObservedAt.Equal(obsTime) {
		t.Fatalf("observedAt mutated: got %v, want %v", eval.ObservedAt, obsTime)
	}
	if math.Abs(eval.DeliveryDelayMs-7_200_000.0) > 1e-3 {
		t.Fatalf("expected DeliveryDelayMs=7200000, got %.3f", eval.DeliveryDelayMs)
	}
	if eval.Quarantined {
		t.Fatalf("valid 2-hour offline catch-up should not be quarantined: %+v", eval)
	}
	if !eval.TimeQualityWarning || eval.CrossNodeCausalConfidence != ConfidenceLow {
		t.Fatalf("expected aged uncertainty to trigger TimeQualityWarning and ConfidenceLow, got %+v", eval)
	}
	if math.Abs(est.Estimate().ClockOffsetMs-100.0) > 1e-6 {
		t.Fatalf("2h offline catch-up altered ClockOffsetMs to %.3f", est.Estimate().ClockOffsetMs)
	}

	// Backward clock jump before last sample T4 invalidates stale estimate.
	clk.Set(base.Add(-1 * time.Hour))
	jumped := est.Estimate()
	if jumped.HasEstimate || jumped.Quality != TimeQualityUnknown {
		t.Fatalf("expected backward clock jump to invalidate estimate, got %+v", jumped)
	}
}

func TestClockOffsetWarningQuarantineAndMonotonicDuration(t *testing.T) {
	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	clk := NewFakeClock(base)
	cfg := DefaultClockConfig()
	cfg.MaxQuarantineSize = 4
	est := NewClockEstimator(clk, cfg)

	// Client clock is +45s ahead of server -> clock_offset_ms = server - client = -45,000ms (> 30s threshold).
	_, err := est.RecordExchange(ExchangeSample{
		T1: base.Add(45*time.Second - 20*time.Millisecond),
		T2: base.Add(-10 * time.Millisecond),
		T3: base.Add(-10 * time.Millisecond),
		T4: base.Add(45 * time.Second),
	})
	if err != nil {
		t.Fatalf("RecordExchange failed: %v", err)
	}
	clk.Set(base.Add(45 * time.Second))

	serverNow := base
	clientNow := base.Add(45 * time.Second)

	// Normal event at clientNow (adjusted server time == serverNow): NOT quarantined, warning flagged, confidence downgraded.
	normalEval := est.EvaluateEventTime(clientNow, serverNow, 5_000_000_000)
	if normalEval.Quarantined {
		t.Fatalf("offset-adjusted current event should not be quarantined: %+v", normalEval)
	}
	if !normalEval.TimeQualityWarning || normalEval.CrossNodeCausalConfidence != ConfidenceLow {
		t.Fatalf("expected TimeQualityWarning and low causal confidence when |offset|>30s, got %+v", normalEval)
	}
	if !normalEval.ObservedAt.Equal(clientNow) {
		t.Fatalf("original ObservedAt must remain preserved")
	}

	// Event +4m ahead beyond estimated offset: within +5m threshold, not quarantined.
	withinWindow := est.EvaluateEventTime(clientNow.Add(4*time.Minute), serverNow, 6_000_000_000)
	if withinWindow.Quarantined {
		t.Fatalf("event +4m beyond offset should not be quarantined: %+v", withinWindow)
	}

	// Event +6m ahead beyond estimated offset: quarantined into bounded buffer, excluded from primary view.
	farFuture := est.EvaluateEventTime(clientNow.Add(6*time.Minute), serverNow, 7_000_000_000)
	if !farFuture.Quarantined || farFuture.QuarantineReason != "far_future_beyond_offset" {
		t.Fatalf("expected far_future quarantine, got %+v", farFuture)
	}

	// Severely out-of-bounds past (Unix epoch 1970): quarantined.
	epochPast := est.EvaluateEventTime(time.Unix(100, 0).UTC(), serverNow, 8_000_000_000)
	if !epochPast.Quarantined || epochPast.QuarantineReason != "out_of_bounds_past" {
		t.Fatalf("expected out_of_bounds_past quarantine, got %+v", epochPast)
	}

	// Verify bounded quarantine overflow (MaxQuarantineSize=4).
	for i := 0; i < 6; i++ {
		qEv := est.EvaluateEventTime(clientNow.Add(time.Duration(10+i)*time.Minute), serverNow, int64(10+i)*1e9)
		if !qEv.Quarantined {
			t.Fatalf("expected quarantine at iteration %d", i)
		}
	}
	if len(est.QuarantinedEvents()) != 4 {
		t.Fatalf("quarantine buffer exceeded MaxQuarantineSize: got %d", len(est.QuarantinedEvents()))
	}
	if est.QuarantineDroppedCount() != 4 { // 2 initial + 6 loop = 8 total, cap 4 => 4 evicted
		t.Fatalf("expected 4 evicted quarantine entries, got %d", est.QuarantineDroppedCount())
	}
	for _, pe := range est.PrimaryEvents() {
		if pe.Quarantined {
			t.Fatalf("quarantined event polluted primary view: %+v", pe)
		}
	}

	// Intra-session duration uses strictly monotonicOffsetNS delta.
	dur, err := SessionDuration(12_000_000_000, 27_500_000_000)
	if err != nil || dur != 15500*time.Millisecond {
		t.Fatalf("unexpected monotonic duration: %v, %v", dur, err)
	}
	if _, err := SessionDuration(20_000_000_000, 10_000_000_000); !errors.Is(err, ErrInvalidMonotonicRange) {
		t.Fatalf("expected ErrInvalidMonotonicRange on regression, got %v", err)
	}
}

type recordingPeerDialer struct {
	mu          sync.Mutex
	dialedAddrs []string
	peer        PeerIdentity
	targetAddr  string // optional override for connecting to httptest listener
}

func (d *recordingPeerDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, PeerIdentity, error) {
	d.mu.Lock()
	d.dialedAddrs = append(d.dialedAddrs, addr)
	target := d.targetAddr
	if target == "" {
		target = addr
	}
	peer := d.peer
	d.mu.Unlock()

	var nd net.Dialer
	conn, err := nd.DialContext(ctx, network, target)
	if err != nil {
		return nil, PeerIdentity{}, err
	}
	return conn, peer, nil
}

func generateTestCert(t *testing.T, dnsNames []string, notBefore, notAfter time.Time) (tls.Certificate, *x509.CertPool) {
	t.Helper()

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Observer Test CA"},
		NotBefore:             time.Now().Add(-24 * time.Hour),
		NotAfter:              time.Now().Add(48 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA cert: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse CA cert: %v", err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate leaf key: %v", err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: dnsNames[0]},
		DNSNames:     dnsNames,
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create leaf cert: %v", err)
	}

	leafKeyBytes, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		t.Fatalf("marshal leaf key: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: leafKeyBytes})
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("build tls.Certificate: %v", err)
	}

	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	return tlsCert, pool
}

func TestDialPolicySchemeAAndCWithSNIOverride(t *testing.T) {
	// 1. Scheme A HTTP server over verified Tailnet vs spoofed CGNAT / mismatched node.
	schemeASrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("scheme-a-ok"))
	}))
	defer schemeASrv.Close()

	aDialer := &recordingPeerDialer{
		targetAddr: schemeASrv.Listener.Addr().String(),
		peer: PeerIdentity{
			NodeID:                 "node_srv_a",
			TailnetIP:              "100.100.10.20",
			Channel:                ChannelVerifiedTailnet,
			VerifiedByControlPlane: true,
		},
	}

	clientA, err := NewVerifiedHTTPClient(DialPolicyConfig{
		BaseURL:         "http://100.100.10.20:8080",
		ServerNodeID:    "node_srv_a",
		Channel:         ChannelVerifiedTailnet,
		TransportDialer: aDialer,
	})
	if err != nil {
		t.Fatalf("Scheme A client build failed: %v", err)
	}
	resp, err := clientA.Get("http://100.100.10.20:8080/api/v1/nodes")
	if err != nil {
		t.Fatalf("Scheme A GET failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Scheme A status=%d, want 200", resp.StatusCode)
	}

	// Spoofed CGNAT over ChannelSystemNetwork MUST fail.
	if _, err := NewVerifiedHTTPClient(DialPolicyConfig{
		BaseURL:         "http://100.64.5.10:8080",
		ServerNodeID:    "node_srv_a",
		Channel:         ChannelSystemNetwork,
		TransportDialer: aDialer,
	}); !errors.Is(err, ErrUnverifiedTailnetChannel) {
		t.Fatalf("expected ErrUnverifiedTailnetChannel for spoofed CGNAT over system network, got %v", err)
	}

	// Mismatched peer node ID MUST fail on dial.
	mismatchDialer := &recordingPeerDialer{
		targetAddr: schemeASrv.Listener.Addr().String(),
		peer: PeerIdentity{
			NodeID:                 "node_rogue_99",
			TailnetIP:              "100.100.10.20",
			Channel:                ChannelVerifiedTailnet,
			VerifiedByControlPlane: true,
		},
	}
	clientMismatch, err := NewVerifiedHTTPClient(DialPolicyConfig{
		BaseURL:         "http://100.100.10.20:8080",
		ServerNodeID:    "node_srv_a",
		Channel:         ChannelVerifiedTailnet,
		TransportDialer: mismatchDialer,
	})
	if err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}
	if _, err := clientMismatch.Get("http://100.100.10.20:8080/api/v1/nodes"); !errors.Is(err, ErrPeerNodeMismatch) {
		t.Fatalf("expected ErrPeerNodeMismatch, got %v", err)
	}

	// 2. Scheme C HTTPS with custom SAN cert matching observer.example.com dialed via loopback IP override.
	validCert, caPool := generateTestCert(t, []string{"observer.example.com"}, time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour))

	var seenHost, seenSNI string
	schemeCSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHost = r.Host
		if r.TLS != nil {
			seenSNI = r.TLS.ServerName
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("scheme-c-ok"))
	}))
	schemeCSrv.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{validCert},
	}
	schemeCSrv.StartTLS()
	defer schemeCSrv.Close()

	_, cPort, err := net.SplitHostPort(schemeCSrv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("split listener addr: %v", err)
	}

	cDialer := &recordingPeerDialer{
		peer: PeerIdentity{
			NodeID:                 "node_srv_c",
			TailnetIP:              "127.0.0.1",
			Channel:                ChannelVerifiedTailnet,
			VerifiedByControlPlane: true,
		},
	}

	baseURLC := "https://observer.example.com:" + cPort
	clientC, err := NewVerifiedHTTPClient(DialPolicyConfig{
		BaseURL:                       baseURLC,
		ServerNodeID:                  "node_srv_c",
		ServerTailnetIP:               "127.0.0.1",
		AllowLoopbackOverrideForTests: true,
		Channel:                       ChannelVerifiedTailnet,
		RootCAs:                       caPool,
		TransportDialer:               cDialer,
	})
	if err != nil {
		t.Fatalf("Scheme C build failed: %v", err)
	}
	respC, err := clientC.Get(baseURLC + "/api/v1/nodes")
	if err != nil {
		t.Fatalf("Scheme C GET via ServerTailnetIP override failed: %v", err)
	}
	_ = respC.Body.Close()

	if len(cDialer.dialedAddrs) != 1 || cDialer.dialedAddrs[0] != "127.0.0.1:"+cPort {
		t.Fatalf("expected direct dial to 127.0.0.1:%s, got %v", cPort, cDialer.dialedAddrs)
	}
	if seenHost != "observer.example.com:"+cPort || seenSNI != "observer.example.com" {
		t.Fatalf("expected Host=observer.example.com:%s & SNI=observer.example.com, got Host=%q SNI=%q", cPort, seenHost, seenSNI)
	}

	// Negative TLS test 1: Untrusted pool (empty/wrong CA) must fail without HTTP downgrade.
	emptyPool := x509.NewCertPool()
	untrustedClient, err := NewVerifiedHTTPClient(DialPolicyConfig{
		BaseURL:                       baseURLC,
		ServerNodeID:                  "node_srv_c",
		ServerTailnetIP:               "127.0.0.1",
		AllowLoopbackOverrideForTests: true,
		Channel:                       ChannelVerifiedTailnet,
		RootCAs:                       emptyPool,
		TransportDialer:               cDialer,
	})
	if err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}
	if _, err := untrustedClient.Get(baseURLC + "/api/v1/nodes"); err == nil {
		t.Fatalf("expected TLS verification failure for untrusted CA")
	}

	// Negative TLS test 2: Wrong SAN certificate must fail.
	wrongSANCert, wrongCAPool := generateTestCert(t, []string{"wrong.example.com"}, time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour))
	wrongSANSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	wrongSANSrv.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{wrongSANCert}}
	wrongSANSrv.StartTLS()
	defer wrongSANSrv.Close()
	_, wrongPort, _ := net.SplitHostPort(wrongSANSrv.Listener.Addr().String())
	wrongSANClient, err := NewVerifiedHTTPClient(DialPolicyConfig{
		BaseURL:                       "https://observer.example.com:" + wrongPort,
		ServerNodeID:                  "node_srv_c",
		ServerTailnetIP:               "127.0.0.1",
		AllowLoopbackOverrideForTests: true,
		Channel:                       ChannelVerifiedTailnet,
		RootCAs:                       wrongCAPool,
		TransportDialer:               cDialer,
	})
	if err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}
	if _, err := wrongSANClient.Get("https://observer.example.com:" + wrongPort + "/api/v1/nodes"); err == nil {
		t.Fatalf("expected hostname mismatch error for wrong SAN certificate")
	}

	// Negative TLS test 3: Expired cert must fail.
	expiredCert, expPool := generateTestCert(t, []string{"observer.example.com"}, time.Now().Add(-48*time.Hour), time.Now().Add(-time.Hour))
	expSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	expSrv.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{expiredCert}}
	expSrv.StartTLS()
	defer expSrv.Close()
	_, expPort, _ := net.SplitHostPort(expSrv.Listener.Addr().String())
	expClient, _ := NewVerifiedHTTPClient(DialPolicyConfig{
		BaseURL:                       "https://observer.example.com:" + expPort,
		ServerNodeID:                  "node_srv_c",
		ServerTailnetIP:               "127.0.0.1",
		AllowLoopbackOverrideForTests: true,
		Channel:                       ChannelVerifiedTailnet,
		RootCAs:                       expPool,
		TransportDialer:               cDialer,
	})
	if _, err := expClient.Get("https://observer.example.com:" + expPort + "/api/v1/nodes"); err == nil {
		t.Fatalf("expected certificate expiration error")
	}

	// Negative test 4: Redirect downgrade https -> http MUST be blocked.
	redirSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://observer.example.com:"+cPort+"/downgraded", http.StatusFound)
	}))
	redirSrv.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{validCert}}
	redirSrv.StartTLS()
	defer redirSrv.Close()
	_, redirPort, _ := net.SplitHostPort(redirSrv.Listener.Addr().String())
	redirClient, _ := NewVerifiedHTTPClient(DialPolicyConfig{
		BaseURL:                       "https://observer.example.com:" + redirPort,
		ServerNodeID:                  "node_srv_c",
		ServerTailnetIP:               "127.0.0.1",
		AllowLoopbackOverrideForTests: true,
		Channel:                       ChannelVerifiedTailnet,
		RootCAs:                       caPool,
		TransportDialer:               cDialer,
	})
	if _, err := redirClient.Get("https://observer.example.com:" + redirPort + "/"); !errors.Is(err, ErrTLSProtocolDowngrade) {
		t.Fatalf("expected ErrTLSProtocolDowngrade on https->http redirect, got %v", err)
	}

	// Negative test 5: FakeIP 198.18.0.5 rejected in ServerTailnetIP and in ResolveHost.
	if _, err := NewVerifiedHTTPClient(DialPolicyConfig{
		BaseURL:         "https://observer.example.com",
		ServerNodeID:    "node_srv_c",
		ServerTailnetIP: "198.18.0.5",
		Channel:         ChannelVerifiedTailnet,
		TransportDialer: cDialer,
	}); !errors.Is(err, ErrFakeIPRejected) {
		t.Fatalf("expected ErrFakeIPRejected, got %v", err)
	}
	fakeDNSClient, err := NewVerifiedHTTPClient(DialPolicyConfig{
		BaseURL:         "https://observer.example.com",
		ServerNodeID:    "node_srv_c",
		Channel:         ChannelVerifiedTailnet,
		TransportDialer: cDialer,
		ResolveHost: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("198.18.0.12")}, nil
		},
	})
	if err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}
	if _, err := fakeDNSClient.Get("https://observer.example.com/api/v1/nodes"); !errors.Is(err, ErrFakeIPRejected) {
		t.Fatalf("expected ErrFakeIPRejected from DNS FakeIP resolution, got %v", err)
	}

	// Negative test 6: Cross-host HTTPS redirect blocked.
	crossSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.example.com/steal", http.StatusFound)
	}))
	crossSrv.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{validCert}}
	crossSrv.StartTLS()
	defer crossSrv.Close()
	_, crossPort, _ := net.SplitHostPort(crossSrv.Listener.Addr().String())
	crossClient, _ := NewVerifiedHTTPClient(DialPolicyConfig{
		BaseURL:                       "https://observer.example.com:" + crossPort,
		ServerNodeID:                  "node_srv_c",
		ServerTailnetIP:               "127.0.0.1",
		AllowLoopbackOverrideForTests: true,
		Channel:                       ChannelVerifiedTailnet,
		RootCAs:                       caPool,
		TransportDialer:               cDialer,
	})
	if _, err := crossClient.Get("https://observer.example.com:" + crossPort + "/"); !errors.Is(err, ErrCrossOriginRedirectBlocked) {
		t.Fatalf("expected ErrCrossOriginRedirectBlocked, got %v", err)
	}

	// Negative/positive test 7: Public backup channel enforcement.
	if _, err := NewVerifiedHTTPClient(DialPolicyConfig{
		BaseURL:             "https://backup.example.com",
		Channel:             ChannelAuthorizedPublicBackup,
		PublicBackupEnabled: false,
		TransportDialer:     cDialer,
	}); !errors.Is(err, ErrPublicBackupNotAuthorized) {
		t.Fatalf("expected ErrPublicBackupNotAuthorized when toggle off, got %v", err)
	}
	if _, err := NewVerifiedHTTPClient(DialPolicyConfig{
		BaseURL:             "http://backup.example.com",
		Channel:             ChannelAuthorizedPublicBackup,
		PublicBackupEnabled: true,
		TransportDialer:     cDialer,
	}); !errors.Is(err, ErrInvalidDialPolicy) {
		t.Fatalf("expected ErrInvalidDialPolicy for http:// public backup, got %v", err)
	}

	// Negative test 8: Direct call with a Scheme C client to http:// or another host MUST be blocked before dialing.
	beforeDials := len(cDialer.dialedAddrs)
	if _, err := clientC.Get("http://observer.example.com:" + cPort + "/api/v1/nodes"); !errors.Is(err, ErrTLSProtocolDowngrade) {
		t.Fatalf("expected ErrTLSProtocolDowngrade on direct http:// request, got %v", err)
	}
	if _, err := clientC.Get("https://evil.example.com/api/v1/nodes"); !errors.Is(err, ErrCrossOriginRedirectBlocked) {
		t.Fatalf("expected ErrCrossOriginRedirectBlocked on direct cross-host request, got %v", err)
	}
	if len(cDialer.dialedAddrs) != beforeDials {
		t.Fatalf("pinned RoundTripper should block mismatched requests before DialContext: before=%d after=%d", beforeDials, len(cDialer.dialedAddrs))
	}
}

func TestOriginFirewallIsolationAndHeaderStripping(t *testing.T) {
	var seenSpoofHeaders bool
	var seenListener ListenerKind

	downstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Tailnet-Peer") != "" ||
			r.Header.Get("X-Forwarded-User") != "" ||
			r.Header.Get("X-Observer-Admin") != "" {
			seenSpoofHeaders = true
		}
		if lk, ok := ContextListenerKind(r.Context()); ok {
			seenListener = lk
		}
		if r.URL.Path == "/api/v1/telemetry/batch" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	validateAgent := func(tok string) (AgentIdentity, bool) {
		switch tok {
		case "obs_tok_bound_valid":
			return AgentIdentity{AgentID: "ag_1", NodeID: "node_1", TailnetID: "tn_1", BoundToTailnet: true}, true
		case "obs_boot_one_time":
			return AgentIdentity{AgentID: "ag_boot", BoundToTailnet: false, IsBootstrap: true}, true
		default:
			return AgentIdentity{}, false
		}
	}
	validatePubSess := func(r *http.Request) (PublicSession, bool) {
		c, err := r.Cookie("__Host-obs_pub_session")
		if err != nil || c.Value != "pub-sess-ok" {
			return PublicSession{}, false
		}
		return PublicSession{SessionID: c.Value, Username: "viewer"}, true
	}

	tests := []struct {
		name           string
		pubWeb         bool
		pubTel         bool
		method         string
		path           string
		authBearer     string
		pubCookie      string
		wantStatusCode int
	}{
		{"block_register", true, true, http.MethodPost, "/api/v1/agents/register", "obs_tok_bound_valid", "pub-sess-ok", http.StatusForbidden},
		{"block_policy", true, true, http.MethodGet, "/api/v1/agents/policy", "obs_tok_bound_valid", "pub-sess-ok", http.StatusForbidden},
		{"block_diagnostics", true, true, http.MethodPost, "/api/v1/diagnostics", "obs_tok_bound_valid", "pub-sess-ok", http.StatusForbidden},
		{"block_auth_password", true, true, http.MethodPost, "/api/v1/auth/password", "obs_tok_bound_valid", "pub-sess-ok", http.StatusForbidden},
		{"block_credentials", true, true, http.MethodPost, "/api/v1/credentials/rotate", "obs_tok_bound_valid", "pub-sess-ok", http.StatusForbidden},
		{"block_manager_approve", true, true, http.MethodPost, "/manager/approve", "obs_tok_bound_valid", "pub-sess-ok", http.StatusForbidden},
		{"block_traversal_register", true, true, http.MethodPost, "/api/v1/nodes/../../api/v1/agents/register", "obs_tok_bound_valid", "pub-sess-ok", http.StatusForbidden},
		{"block_traversal_to_valid_read", true, true, http.MethodGet, "/api/v1/nodes/../nodes", "obs_tok_bound_valid", "pub-sess-ok", http.StatusForbidden},
		{"block_encoded_traversal", true, true, http.MethodGet, "/api/v1/nodes/%2e%2e/nodes", "obs_tok_bound_valid", "pub-sess-ok", http.StatusForbidden},
		{"telemetry_toggle_off", true, false, http.MethodPost, "/api/v1/telemetry/batch", "obs_tok_bound_valid", "", http.StatusForbidden},
		{"telemetry_missing_token", false, true, http.MethodPost, "/api/v1/telemetry/batch", "", "", http.StatusUnauthorized},
		{"telemetry_bootstrap_rejected", false, true, http.MethodPost, "/api/v1/telemetry/batch", "obs_boot_one_time", "", http.StatusForbidden},
		{"telemetry_pub_cookie_rejected", false, true, http.MethodPost, "/api/v1/telemetry/batch", "", "pub-sess-ok", http.StatusUnauthorized},
		{"telemetry_bound_token_ok", false, true, http.MethodPost, "/api/v1/telemetry/batch", "obs_tok_bound_valid", "", http.StatusAccepted},
		{"web_toggle_off", false, true, http.MethodGet, "/api/v1/nodes", "", "pub-sess-ok", http.StatusForbidden},
		{"web_unauth_rejected", true, false, http.MethodGet, "/api/v1/nodes", "", "", http.StatusUnauthorized},
		{"web_mutating_rejected", true, false, http.MethodPost, "/api/v1/nodes", "", "pub-sess-ok", http.StatusForbidden},
		{"web_readonly_ok", true, false, http.MethodGet, "/api/v1/nodes", "", "pub-sess-ok", http.StatusOK},
		{"all_toggles_off", false, false, http.MethodGet, "/api/v1/nodes", "", "pub-sess-ok", http.StatusForbidden},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			seenSpoofHeaders = false
			seenListener = ""

			handler := NewOriginFirewallHandler(OriginPolicyConfig{
				PublicWebEnabled:       tc.pubWeb,
				PublicTelemetryEnabled: tc.pubTel,
				AllowedOriginHosts:     []string{"pub.example.com"},
				ValidateAgentToken:     validateAgent,
				ValidatePublicSession:  validatePubSess,
			}, downstream)

			req := httptest.NewRequest(tc.method, "https://pub.example.com"+tc.path, nil)
			req.Header.Set("X-Tailnet-Peer", "spoofed-peer")
			req.Header.Set("X-Forwarded-User", "admin")
			req.Header.Set("X-Observer-Admin", "true")
			if tc.authBearer != "" {
				req.Header.Set("Authorization", "Bearer "+tc.authBearer)
			}
			if tc.pubCookie != "" {
				req.AddCookie(&http.Cookie{Name: "__Host-obs_pub_session", Value: tc.pubCookie})
			}

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatusCode {
				t.Fatalf("status=%d, want %d (body=%q)", rec.Code, tc.wantStatusCode, rec.Body.String())
			}
			if seenSpoofHeaders {
				t.Fatalf("spoofed identity headers leaked to downstream handler")
			}
			if rec.Code < 400 && seenListener != ListenerObserverOrigin {
				t.Fatalf("expected ListenerObserverOrigin in context, got %q", seenListener)
			}
		})
	}

	// Verify downstream sees normalized r.URL.Path without redundant slashes.
	var seenNormalizedPath string
	normHandler := NewOriginFirewallHandler(OriginPolicyConfig{
		PublicWebEnabled:      true,
		AllowedOriginHosts:    []string{"pub.example.com"},
		ValidatePublicSession: validatePubSess,
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenNormalizedPath = r.URL.Path
		w.WriteHeader(http.StatusOK)
	}))
	normReq := httptest.NewRequest(http.MethodGet, "https://pub.example.com//api/v1//nodes", nil)
	normReq.AddCookie(&http.Cookie{Name: "__Host-obs_pub_session", Value: "pub-sess-ok"})
	normRec := httptest.NewRecorder()
	normHandler.ServeHTTP(normRec, normReq)
	if normRec.Code != http.StatusOK || seenNormalizedPath != "/api/v1/nodes" {
		t.Fatalf("expected 200 with normalized path /api/v1/nodes, got status=%d path=%q", normRec.Code, seenNormalizedPath)
	}

	// Tailnet private handler allows register/policy/diagnostics but still blocks manager approval.
	privHandler := NewTailnetPrivateHandler(downstream)
	reqReg := httptest.NewRequest(http.MethodPost, "http://100.100.10.20:8080/api/v1/agents/register", nil)
	recReg := httptest.NewRecorder()
	privHandler.ServeHTTP(recReg, reqReg)
	if recReg.Code != http.StatusOK {
		t.Fatalf("expected Tailnet private register 200, got %d", recReg.Code)
	}
	reqMgr := httptest.NewRequest(http.MethodPost, "http://100.100.10.20:8080/manager/approve", nil)
	recMgr := httptest.NewRecorder()
	privHandler.ServeHTTP(recMgr, reqMgr)
	if recMgr.Code != http.StatusForbidden {
		t.Fatalf("expected Tailnet Server listener to reject /manager/approve with 403, got %d", recMgr.Code)
	}
}

func TestSessionGuardAndManagerWebApproval(t *testing.T) {
	clk := NewFakeClock(time.Date(2026, 12, 10, 11, 0, 0, 0, time.UTC))
	guard := NewSessionGuard(clk)

	// Scheme A HTTP cookie attributes.
	cookieA, recA, err := guard.IssueCookie(ScopeServerSchemeA, "alice", 15*time.Minute)
	if err != nil {
		t.Fatalf("IssueCookie Scheme A: %v", err)
	}
	if !cookieA.HttpOnly || cookieA.Secure || cookieA.SameSite != http.SameSiteLaxMode {
		t.Fatalf("unexpected Scheme A cookie flags: %+v", cookieA)
	}

	// Scheme A POST checks Host allowlist and CSRF token.
	postA := httptest.NewRequest(http.MethodPost, "http://100.100.10.20:8080/api/v1/watch", nil)
	postA.AddCookie(cookieA)
	if _, err := guard.ValidateRequest(ScopeServerSchemeA, []string{"100.100.10.20"}, postA); !errors.Is(err, ErrCSRFValidationFailed) {
		t.Fatalf("expected ErrCSRFValidationFailed without CSRF header, got %v", err)
	}
	postA.Header.Set("X-CSRF-Token", recA.CSRFToken)
	postA.Header.Set("Origin", "http://100.100.10.20:8080")
	if _, err := guard.ValidateRequest(ScopeServerSchemeA, []string{"100.100.10.20"}, postA); err != nil {
		t.Fatalf("expected valid Scheme A POST, got %v", err)
	}
	badHostA := httptest.NewRequest(http.MethodGet, "http://evil.example.com:8080/api/v1/nodes", nil)
	badHostA.AddCookie(cookieA)
	if _, err := guard.ValidateRequest(ScopeServerSchemeA, []string{"100.100.10.20"}, badHostA); !errors.Is(err, ErrHostNotAllowed) {
		t.Fatalf("expected ErrHostNotAllowed, got %v", err)
	}

	// Scheme C / Public HTTPS cookie must be Secure + HttpOnly.
	cookieC, _, err := guard.IssueCookie(ScopeServerSchemeC, "alice", 15*time.Minute)
	if err != nil || !cookieC.Secure || !cookieC.HttpOnly {
		t.Fatalf("expected Secure+HttpOnly Scheme C cookie, got %+v, err=%v", cookieC, err)
	}

	// Manager Web Approval handler checks.
	cookieMgr, recMgr, err := guard.IssueCookie(ScopeManagerApproval, "mgr-admin", 10*time.Minute)
	if err != nil || !cookieMgr.Secure || !cookieMgr.HttpOnly {
		t.Fatalf("expected Secure+HttpOnly Manager cookie, got %+v, err=%v", cookieMgr, err)
	}

	mgrSrv := httptest.NewTLSServer(NewManagerApprovalHandler(guard, []string{"mgr.example.com"}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("approved"))
	})))
	defer mgrSrv.Close()

	// 1. Plaintext HTTP request to Manager approval middleware MUST return 403 + frame-ancestors headers.
	plainReq := httptest.NewRequest(http.MethodPost, "http://mgr.example.com/manager/approve", nil)
	plainReq.AddCookie(cookieMgr)
	plainReq.Header.Set("X-CSRF-Token", recMgr.CSRFToken)
	plainRec := httptest.NewRecorder()
	NewManagerApprovalHandler(guard, []string{"mgr.example.com"}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(plainRec, plainReq)
	if plainRec.Code != http.StatusForbidden {
		t.Fatalf("plaintext Manager approval got %d, want 403", plainRec.Code)
	}
	if plainRec.Header().Get("X-Frame-Options") != "DENY" || plainRec.Header().Get("Content-Security-Policy") != "frame-ancestors 'none'" {
		t.Fatalf("missing frame-busting headers: %v", plainRec.Header())
	}

	// 2. TLS request carrying Server Scheme C cookie MUST be rejected (403).
	tlsClient := mgrSrv.Client()
	reqServerCookie, _ := http.NewRequest(http.MethodPost, mgrSrv.URL+"/manager/approve", nil)
	reqServerCookie.Host = "mgr.example.com"
	reqServerCookie.AddCookie(cookieC)
	respCross, err := tlsClient.Do(reqServerCookie)
	if err != nil {
		t.Fatalf("TLS request failed: %v", err)
	}
	_ = respCross.Body.Close()
	if respCross.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 rejecting Server cookie on Manager approval, got %d", respCross.StatusCode)
	}

	// 3. TLS request with valid Manager cookie + CSRF + allowed Host succeeds and carries DENY/frame-ancestors 'none'.
	reqValidMgr, _ := http.NewRequest(http.MethodPost, mgrSrv.URL+"/manager/approve", nil)
	reqValidMgr.Host = "mgr.example.com"
	reqValidMgr.AddCookie(cookieMgr)
	reqValidMgr.Header.Set("X-CSRF-Token", recMgr.CSRFToken)
	respOK, err := tlsClient.Do(reqValidMgr)
	if err != nil {
		t.Fatalf("TLS valid Manager request failed: %v", err)
	}
	body, _ := io.ReadAll(respOK.Body)
	_ = respOK.Body.Close()
	if respOK.StatusCode != http.StatusOK || string(body) != "approved" {
		t.Fatalf("expected 200 approved, got %d %q", respOK.StatusCode, string(body))
	}
	if respOK.Header.Get("X-Frame-Options") != "DENY" || respOK.Header.Get("Content-Security-Policy") != "frame-ancestors 'none'" {
		t.Fatalf("missing frame-busting headers on TLS response: %v", respOK.Header)
	}
}

func TestTargetSwitchCredentialAndQueueIsolation(t *testing.T) {
	clk := NewFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))

	// Mutual exclusion validation must reject empty or conflicting credentials without leaking secrets.
	if _, err := ValidateCredentialConfig(CredentialConfig{}); !errors.Is(err, ErrCredentialMissing) {
		t.Fatalf("expected ErrCredentialMissing, got %v", err)
	}
	_, conflictErr := ValidateCredentialConfig(CredentialConfig{
		Token:          "obs_tok_secret_one",
		BootstrapToken: "obs_boot_secret_two",
	})
	if !errors.Is(conflictErr, ErrCredentialConflict) {
		t.Fatalf("expected ErrCredentialConflict, got %v", conflictErr)
	}
	if strings.Contains(conflictErr.Error(), "obs_tok_secret_one") || strings.Contains(conflictErr.Error(), "obs_boot_secret_two") {
		t.Fatalf("credential validation error leaked secret: %v", conflictErr)
	}

	nsA := TargetNamespace{
		ServerNodeID: "node_server_alpha",
		TailnetID:    "tn_alpha",
		LocalNodeID:  "node_mobile_1",
		InstanceID:   "inst_flclash_1",
		TargetURL:    "http://100.100.10.20:8080",
	}
	nsB := TargetNamespace{
		ServerNodeID:    "node_server_beta",
		TailnetID:       "tn_alpha",
		LocalNodeID:     "node_mobile_1",
		InstanceID:      "inst_flclash_1",
		TargetURL:       "https://observer-beta.example.com",
		PublicBackupURL: "https://backup-beta.example.com",
	}
	if nsA.Key() == nsB.Key() {
		t.Fatalf("expected distinct namespace keys")
	}

	store := NewTargetIsolatedStore(clk)
	ctxA, err := store.SwitchTarget(context.Background(), nsA, CredentialConfig{Token: "obs_tok_alpha_ONLY"}, 16)
	if err != nil {
		t.Fatalf("activate target A failed: %v", err)
	}
	for i := uint64(1); i <= 5; i++ {
		res, enqErr := store.EnqueueActive(TelemetryEvent{
			Sequence:   i,
			ObservedAt: clk.Now(),
			EventType:  "path.changed",
			Priority:   PriorityNormal,
			Payload:    "target-a-telemetry",
		})
		if enqErr != nil || !res.Accepted {
			t.Fatalf("enqueue on target A failed: %+v, %v", res, enqErr)
		}
	}

	batchA, err := store.NextBatchForActiveTarget(10)
	if err != nil || len(batchA.Events) != 5 || batchA.Credential.Token != "obs_tok_alpha_ONLY" {
		t.Fatalf("unexpected batch A: %+v, err=%v", batchA, err)
	}

	// Switch target A -> B: ctxA must cancel immediately, A's credentials and queue sealed!
	ctxB, err := store.SwitchTarget(context.Background(), nsB, CredentialConfig{TokenRef: "keyring://observer/beta"}, 16)
	if err != nil {
		t.Fatalf("switch target B failed: %v", err)
	}
	select {
	case <-ctxA.Done():
	default:
		t.Fatalf("expected old target A context to cancel immediately on SwitchTarget")
	}
	if ctxB.Err() != nil {
		t.Fatalf("new target B context should be active, got %v", ctxB.Err())
	}

	// NextBatchForActiveTarget MUST NEVER return A's credentials or A's 5 unsent events!
	batchBEmpty, err := store.NextBatchForActiveTarget(10)
	if err != nil {
		t.Fatalf("NextBatchForActiveTarget on empty B failed: %v", err)
	}
	if batchBEmpty.Credential.Token != "" || batchBEmpty.Credential.TokenRef != "keyring://observer/beta" || len(batchBEmpty.Events) != 0 {
		t.Fatalf("target leakage detected after switch: %+v", batchBEmpty)
	}

	// Stale ACK from Target A epoch must fail.
	if _, err := store.AckActiveBatch(batchA.Epoch, 5); !errors.Is(err, ErrStaleTargetEpoch) {
		t.Fatalf("expected ErrStaleTargetEpoch for old epoch ACK, got %v", err)
	}

	_, _ = store.EnqueueActive(TelemetryEvent{Sequence: 1, ObservedAt: clk.Now(), EventType: "path.selected", Priority: PriorityHigh, Payload: "target-b-telemetry"})
	batchB, err := store.NextBatchForActiveTarget(10)
	if err != nil || len(batchB.Events) != 1 || batchB.Events[0].Payload != "target-b-telemetry" {
		t.Fatalf("unexpected batch B: %+v, err=%v", batchB, err)
	}
}

func TestBoundedQueueConcurrencyRaceAndOverflow(t *testing.T) {
	clk := NewFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	q := NewBoundedTelemetryQueue(8, "ns_race", clk)

	// Verify priority eviction preserves PriorityHigh over PriorityLow when full.
	for i := uint64(1); i <= 4; i++ {
		q.Enqueue(TelemetryEvent{Sequence: i, ObservedAt: clk.Now(), Priority: PriorityLow, EventType: "sample.low"})
	}
	for i := uint64(5); i <= 8; i++ {
		q.Enqueue(TelemetryEvent{Sequence: i, ObservedAt: clk.Now(), Priority: PriorityHigh, EventType: "path.changed"})
	}
	res := q.Enqueue(TelemetryEvent{Sequence: 9, ObservedAt: clk.Now(), Priority: PriorityNormal, EventType: "probe.completed"})
	if !res.Accepted || !res.DroppedOld || res.QueueDepth != 8 {
		t.Fatalf("expected priority eviction keeping depth 8, got %+v", res)
	}
	// If queue is full with Normal/High and a Low event arrives, drop incoming Low without evicting High.
	qHigh := NewBoundedTelemetryQueue(2, "ns_prio", clk)
	qHigh.Enqueue(TelemetryEvent{Sequence: 1, Priority: PriorityHigh})
	qHigh.Enqueue(TelemetryEvent{Sequence: 2, Priority: PriorityHigh})
	lowRes := qHigh.Enqueue(TelemetryEvent{Sequence: 3, Priority: PriorityLow})
	if lowRes.Accepted || !lowRes.DroppedSelf {
		t.Fatalf("expected incoming PriorityLow to drop when all items are PriorityHigh: %+v", lowRes)
	}
	if qHigh.Stats().DroppedCount != 1 || qHigh.Stats().GapCount != 1 {
		t.Fatalf("expected drop & gap count = 1, got %+v", qHigh.Stats())
	}

	// Concurrent -race stress test: 8 producers + 2 consumers.
	raceQ := NewBoundedTelemetryQueue(32, "ns_concurrent", clk)
	var wg sync.WaitGroup
	for p := 0; p < 8; p++ {
		wg.Add(1)
		go func(pid int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				prio := PriorityNormal
				if i%5 == 0 {
					prio = PriorityLow
				}
				r := raceQ.Enqueue(TelemetryEvent{
					Sequence:  uint64(pid*1000 + i),
					Priority:  prio,
					EventType: "path.changed",
				})
				if r.QueueDepth > 32 {
					t.Errorf("queue exceeded capacity: %d", r.QueueDepth)
				}
			}
		}(p)
	}
	for c := 0; c < 2; c++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 150; i++ {
				_ = raceQ.DequeueBatch(8)
				_ = raceQ.Stats()
			}
		}()
	}
	wg.Wait()

	stats := raceQ.Stats()
	if stats.Depth > stats.Capacity {
		t.Fatalf("final depth %d > capacity %d", stats.Depth, stats.Capacity)
	}
}

func TestFallbackControllerAT13(t *testing.T) {
	// 1. Authorized fallback policy: 401/403, 409, and TLS errors MUST NEVER fall back.
	fc := NewFallbackController(FallbackPolicy{
		ServerAuthorizedPublicBackup: true,
		AgentConfiguredPublicBackup:  true,
		PublicBackupURL:              "https://backup.example.com/api/v1/telemetry/batch",
		MinTailnetRetries:            3,
	})

	for _, nonFallback := range []FailureKind{FailureAuthRejected, FailureTLSVerification, FailureConflict} {
		dec := fc.RecordTailnetFailure(nonFallback)
		if dec.UsePublicBackup || fc.ActiveChannel() != ChannelVerifiedTailnet {
			t.Fatalf("failure %s illegally triggered public backup: %+v", nonFallback, dec)
		}
		if nonFallback == FailureAuthRejected && !dec.StopRetriesForAuth {
			t.Fatalf("expected StopRetriesForAuth on 401/403")
		}
	}

	// 2. Network unreachable triggers fallback ONLY after MinTailnetRetries, and recovers on Tailnet restore.
	for i := 1; i <= 2; i++ {
		dec := fc.RecordTailnetFailure(FailureNetworkUnreachable)
		if dec.UsePublicBackup {
			t.Fatalf("fallback triggered too early on retry %d", i)
		}
	}
	dec3 := fc.RecordTailnetFailure(FailureNetworkUnreachable)
	if !dec3.UsePublicBackup || dec3.Channel != ChannelAuthorizedPublicBackup {
		t.Fatalf("expected authorized public backup on 3rd unreachable retry, got %+v", dec3)
	}
	fc.RecordTailnetRecovered()
	if fc.ActiveChannel() != ChannelVerifiedTailnet {
		t.Fatalf("expected immediate recovery to verified_tailnet, got %s", fc.ActiveChannel())
	}

	// 3. Unauthorized fallback (server toggle off) must remain strictly local-queued.
	unauthFC := NewFallbackController(FallbackPolicy{
		ServerAuthorizedPublicBackup: false,
		AgentConfiguredPublicBackup:  true,
		PublicBackupURL:              "https://backup.example.com",
		MinTailnetRetries:            1,
	})
	if dec := unauthFC.RecordTailnetFailure(FailureNetworkUnreachable); dec.UsePublicBackup || !dec.KeepLocalQueued {
		t.Fatalf("unauthorized public backup must stay local-queued: %+v", dec)
	}
}

func TestRedactSecretsGolden(t *testing.T) {
	input := strings.Join([]string{
		`config sub_url=https://alice:s3cr3tPass@sub.example.com/profile.yaml?token=sub_tok_98765&mode=auto`,
		`tailscale_auth=tskey-auth-test-REDACTED`,
		`Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.synthetic.signature`,
		`{"node_id":"node_work","event":"path.changed","token":"obs_tok_alpha123456","bootstrap_token":"obs_boot_once999"}`,
		`observer:`,
		`  server: https://observer.example.com`,
		`  token: "obs_tok_yaml_value"`,
		`-----BEGIN EC PRIVATE KEY-----`,
		`MHcCAQEEIPsyntheticTestPrivateKeyMaterialDoNotUse000000000000000`,
		`-----END EC PRIVATE KEY-----`,
	}, "\n")

	got := RedactSecrets(input)

	forbidden := []string{
		"alice",
		"s3cr3tPass",
		"sub_tok_98765",
		"tskey-auth-test-REDACTED",
		"eyJhbGciOiJIUzI1NiJ9.synthetic.signature",
		"obs_tok_alpha123456",
		"obs_boot_once999",
		"obs_tok_yaml_value",
		"MHcCAQEEIPsyntheticTestPrivateKeyMaterialDoNotUse000000000000000",
	}
	for _, secret := range forbidden {
		if strings.Contains(got, secret) {
			t.Fatalf("secret %q leaked into redacted output:\n%s", secret, got)
		}
	}

	mustPreserve := []string{
		"sub.example.com/profile.yaml",
		"&mode=auto",
		`"node_id":"node_work"`,
		`"event":"path.changed"`,
		"https://observer.example.com",
		"[REDACTED_PRIVATE_KEY]",
		"[REDACTED_TSKEY]",
		"Bearer [REDACTED_TOKEN]",
		"[REDACTED_USERINFO]@sub.example.com",
	}
	for _, keep := range mustPreserve {
		if !strings.Contains(got, keep) {
			t.Fatalf("expected non-secret diagnostic text %q to be preserved in:\n%s", keep, got)
		}
	}
}
