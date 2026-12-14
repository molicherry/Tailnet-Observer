package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRedactSecretsGoldenAndIdempotency(t *testing.T) {
	t.Parallel()

	raw := strings.Join([]string{
		"-----BEGIN EC PRIVATE KEY-----\nMHcCAQEEIPublicTestPlaceholderMaterialOnlyDoNotUse\n-----END EC PRIVATE KEY-----",
		"key=tskey-auth-test-123456-abcdef",
		"Authorization: Bearer obs_agent_secret_token_999",
		"obs_mgr_token_abc123",
		"dns01=cf_synthetic_api_token_123456",
		"url=https://alice:hunter2@sub.example.com/profile.yaml?token=topsecret&mode=auto",
		`{"node_id":"node_work","event":"path.changed","access_token":"secret_json_val","endpoint":"https://observer.example.com"}`,
		"dns01_api_token=<unset> verifier_tag_auth_key=[REDACTED] api_key=my_explicit_secret",
	}, "\n")

	out1 := RedactSecrets(raw, "my_explicit_secret", "short")
	out2 := RedactSecrets(out1, "my_explicit_secret", "short")
	if out1 != out2 {
		t.Fatalf("RedactSecrets not idempotent:\nfirst:  %s\nsecond: %s", out1, out2)
	}

	mustContain := []string{
		"[REDACTED_PRIVATE_KEY]",
		"[REDACTED_TSKEY]",
		"Bearer [REDACTED_TOKEN]",
		"[REDACTED_TOKEN]",
		"[REDACTED_USERINFO]@sub.example.com",
		"sub.example.com/profile.yaml",
		"&mode=auto",
		`"node_id":"node_work"`,
		`"event":"path.changed"`,
		"https://observer.example.com",
		"dns01_api_token=<unset>",
		"verifier_tag_auth_key=[REDACTED]",
		`"access_token":"[REDACTED]"`,
	}
	for _, want := range mustContain {
		if !strings.Contains(out1, want) {
			t.Errorf("expected redacted output to contain %q, got:\n%s", want, out1)
		}
	}

	mustNotContain := []string{
		"PublicTestPlaceholder",
		"tskey-auth-test-123456-abcdef",
		"obs_agent_secret_token_999",
		"obs_mgr_token_abc123",
		"cf_synthetic_api_token_123456",
		"alice:hunter2",
		"topsecret",
		"secret_json_val",
		"my_explicit_secret",
	}
	for _, forbid := range mustNotContain {
		if strings.Contains(out1, forbid) {
			t.Errorf("redacted output leaked forbidden secret %q:\n%s", forbid, out1)
		}
	}
}

func TestRedactErrorAndSecretString(t *testing.T) {
	t.Parallel()

	if got := RedactError(nil, "secret"); got != nil {
		t.Fatalf("expected nil for nil error, got %v", got)
	}

	plainErr := errors.New("safe diagnostic message")
	if got := RedactError(plainErr); got != plainErr {
		t.Fatalf("expected unchanged error when nothing redacted")
	}

	sentinel := errors.New("upstream failed")
	wrapped := fmt.Errorf("%w: bearer=tskey-auth-secret-999 rawSecret=custom123", sentinel)
	redacted := RedactError(wrapped, "custom123")
	if redacted == nil {
		t.Fatal("expected non-nil redacted error")
	}
	if !errors.Is(redacted, sentinel) {
		t.Fatalf("expected errors.Is(redacted, sentinel) to be true")
	}
	if errors.Unwrap(redacted) != nil {
		t.Fatalf("expected Unwrap() to be nil so inner unredacted text cannot leak")
	}
	if strings.Contains(redacted.Error(), "tskey-auth-secret-999") || strings.Contains(redacted.Error(), "custom123") {
		t.Fatalf("redacted error leaked secret: %q", redacted.Error())
	}

	sec := NewSecretString("super-secret-token")
	if !sec.IsSet() || sec.Value() != "super-secret-token" {
		t.Fatalf("unexpected SecretString state")
	}
	if sec.String() != RedactedPlaceholder || sec.GoString() != RedactedPlaceholder {
		t.Fatalf("SecretString String/GoString leaked value: %q / %q", sec.String(), sec.GoString())
	}
	if sec.LogValue().String() != RedactedPlaceholder {
		t.Fatalf("SecretString LogValue leaked: %q", sec.LogValue().String())
	}
	textBytes, err := sec.MarshalText()
	if err != nil || string(textBytes) != RedactedPlaceholder {
		t.Fatalf("MarshalText failed or leaked: %q (%v)", string(textBytes), err)
	}
	jsonBytes, err := json.Marshal(struct {
		Tok SecretString `json:"tok"`
	}{Tok: sec})
	if err != nil || string(jsonBytes) != `{"tok":"[REDACTED]"}` {
		t.Fatalf("MarshalJSON leaked: %s (%v)", string(jsonBytes), err)
	}

	sec.Clear()
	if sec.IsSet() || sec.String() != "" {
		t.Fatalf("expected cleared SecretString to be empty")
	}
	if err := sec.UnmarshalText([]byte(RedactedPlaceholder)); err != nil || sec.IsSet() {
		t.Fatalf("expected UnmarshalText([REDACTED]) to remain empty")
	}
	if err := sec.UnmarshalText([]byte("new-tok")); err != nil || sec.Value() != "new-tok" {
		t.Fatalf("expected UnmarshalText to load raw token")
	}
}

func TestNetAddrValidators(t *testing.T) {
	t.Parallel()

	if !IsTailnetIP(netip.MustParseAddr("100.64.0.1")) {
		t.Fatal("100.64.0.1 must be valid tailnet IP")
	}
	if !IsTailnetIP(netip.MustParseAddr("fd7a:115c:a1e0::42")) {
		t.Fatal("fd7a:115c:a1e0::42 must be valid tailnet IPv6")
	}
	if !IsTailnetIP(netip.MustParseAddr("::ffff:100.100.100.100")) {
		t.Fatal("mapped v4 CGNAT IP must be accepted")
	}
	if IsTailnetIP(netip.Addr{}) || IsTailnetIP(netip.MustParseAddr("fe80::1%eth0")) {
		t.Fatal("zero or zoned addr must be rejected")
	}

	if !IsFakeIP(netip.MustParseAddr("198.18.0.10")) || !IsFakeIP(netip.MustParseAddr("198.19.255.1")) {
		t.Fatal("198.18.0.0/15 must be recognized as FakeIP")
	}
	if IsFakeIP(netip.Addr{}) || IsFakeIP(netip.MustParseAddr("100.64.0.5")) {
		t.Fatal("non-FakeIP falsely classified")
	}

	if !IsLiteralLoopbackIP(netip.MustParseAddr("127.0.0.1")) || !IsLiteralLoopbackIP(netip.MustParseAddr("::1")) {
		t.Fatal("loopback literals must pass")
	}
	if IsLiteralLoopbackIP(netip.MustParseAddr("10.0.0.1")) {
		t.Fatal("LAN IP is not loopback")
	}

	if _, err := ValidateServerTailnetIP("100.88.1.2"); err != nil {
		t.Fatalf("expected valid server tailnet IP, got %v", err)
	}
	if _, err := ParseTailnetIP("198.18.1.1"); !errors.Is(err, ErrFakeIPForbidden) {
		t.Fatalf("expected ErrFakeIPForbidden, got %v", err)
	}
	if _, err := ParseTailnetIP("fd7a:115c:a1e0::1%eth0"); !errors.Is(err, ErrInvalidTailnetIP) {
		t.Fatalf("expected zone rejection, got %v", err)
	}

	if err := ParseStrictPort(8080); err != nil {
		t.Fatalf("valid port rejected: %v", err)
	}
	for _, bad := range []int{0, -1, 65536} {
		if err := ParseStrictPort(bad); !errors.Is(err, ErrInvalidPort) {
			t.Fatalf("port %d should fail ErrInvalidPort, got %v", bad, err)
		}
	}

	for _, good := range []string{"127.0.0.1:8080", "127.0.1.5:3000", "[::1]:9090"} {
		if _, err := ParseLiteralLoopbackHostPort(good); err != nil {
			t.Fatalf("valid loopback target %q failed: %v", good, err)
		}
	}
	for _, bad := range []string{
		"", "localhost:8080", "0.0.0.0:8080", "192.168.1.10:8080",
		"100.64.0.5:8080", "198.18.0.2:8080", "127.0.0.1:0", "[::1%lo]:8080",
	} {
		if _, err := ParseLiteralLoopbackHostPort(bad); err == nil {
			t.Fatalf("forbidden inbound target %q unexpectedly passed", bad)
		}
	}
}

func TestClockAndT77Estimator(t *testing.T) {
	t.Parallel()

	if (RealClock{}).Now().IsZero() {
		t.Fatal("RealClock returned zero time")
	}
	sc := NewSessionClock()
	if sc.Now().IsZero() || sc.MonotonicOffsetNS() < 0 {
		t.Fatal("SessionClock returned invalid values")
	}
	if (*SessionClock)(nil).MonotonicOffsetNS() != 0 {
		t.Fatal("nil SessionClock should return 0")
	}
	t0 := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	if MonotonicOffsetFrom(t0.Add(time.Second), t0) != 0 {
		t.Fatal("negative diff must clamp to 0")
	}

	fc := NewFakeClock(t0)
	fc.Advance(5 * time.Second)
	fc.Set(t0.Add(-2 * time.Minute)) // wall clock backward step must not regress monotonic offset
	if got := fc.MonotonicOffsetNS(); got != (5 * time.Second).Nanoseconds() {
		t.Fatalf("expected monotonic offset 5s after backward wall jump, got %d", got)
	}

	est := NewClockEstimator(fc, DefaultClockConfig())
	if got := est.Estimate(); got.HasEstimate || got.Quality != TimeQualityUnknown {
		t.Fatalf("expected unknown estimate before samples, got %+v", got)
	}

	// Symmetric 20ms RTT, server +500ms ahead of client.
	base := t0
	wire := ClockExchangeWire{
		T1: base,
		T2: base.Add(510 * time.Millisecond),
		T3: base.Add(520 * time.Millisecond),
		T4: base.Add(40 * time.Millisecond),
	}
	m, err := est.RecordExchange(wire.Sample())
	if err != nil || !m.Valid {
		t.Fatalf("expected valid exchange, got err=%v m=%+v", err, m)
	}
	if m.ClockOffsetMs < 494 || m.ClockOffsetMs > 496 {
		t.Fatalf("expected ~495ms offset, got %.2fms", m.ClockOffsetMs)
	}

	// Invalid sample increments invalid counter.
	_, err = est.RecordExchange(ExchangeSample{T1: base, T2: base, T3: base.Add(-time.Second), T4: base})
	if !errors.Is(err, ErrInvalidExchangeSample) || est.InvalidSampleCount() != 1 {
		t.Fatalf("expected ErrInvalidExchangeSample, got %v count=%d", err, est.InvalidSampleCount())
	}

	// Far-future event quarantine vs normal primary evaluation.
	fc.Set(base.Add(time.Second))
	goodEval := est.EvaluateEventTime(base, base.Add(time.Second), 1000)
	if goodEval.Quarantined || goodEval.CorrectedAt == nil || goodEval.Quality != TimeQualityGood {
		t.Fatalf("expected good event evaluation, got %+v", goodEval)
	}
	futEval := est.EvaluateEventTime(base.Add(24*time.Hour), base.Add(time.Second), 2000)
	if !futEval.Quarantined || futEval.Quality != TimeQualityQuarantined || len(est.QuarantinedEvents()) != 1 {
		t.Fatalf("expected future event to be quarantined, got %+v", futEval)
	}
	if len(est.PrimaryEvents()) != 1 {
		t.Fatalf("expected 1 primary event, got %d", len(est.PrimaryEvents()))
	}

	dur, err := SessionDuration(1_000_000, 5_000_000)
	if err != nil || dur != 4*time.Millisecond {
		t.Fatalf("unexpected SessionDuration: %v %v", dur, err)
	}
	if _, err := SessionDuration(500, 100); !errors.Is(err, ErrInvalidMonotonicRange) {
		t.Fatalf("expected regression error, got %v", err)
	}
}

func TestModelSchemaNegotiationArbitrationAndCodec(t *testing.T) {
	t.Parallel()

	if _, err := NegotiateSchemaVersion(0); !errors.Is(err, ErrUnsupportedSchemaVersion) {
		t.Fatalf("expected ErrUnsupportedSchemaVersion for v0")
	}
	if v, err := NegotiateSchemaVersion(1); err != nil || v != 1 {
		t.Fatalf("expected v1 accepted, got %d (%v)", v, err)
	}
	if _, err := NegotiateSchemaVersion(2); !errors.Is(err, ErrUnsupportedSchemaVersion) {
		t.Fatalf("expected ErrUnsupportedSchemaVersion for v2")
	}

	if got := NormalizeUpstreamPathType("peer_relay_ipv6"); got != PathTypePeerRelay {
		t.Fatalf("expected peer_relay, got %q", got)
	}
	if len(AllEventTypes()) != 15 {
		t.Fatalf("expected 15 canonical event types, got %d", len(AllEventTypes()))
	}
	for _, et := range AllEventTypes() {
		if !et.IsValid() {
			t.Fatalf("canonical event type %q failed IsValid", et)
		}
	}

	// T78 cause arbitration.
	if got := ArbitrateCause(ArbitrationCauseUnderlayConnect, ArbitrationCauseOverlayHandshake); got != ArbitrationCauseOverlayHandshake {
		t.Fatalf("overlay_handshake must outrank underlay_connect")
	}
	if got := ArbitrateCause(ArbitrationCauseOverlayHandshake, ArbitrationCauseUnderlayConnect); got != ArbitrationCauseOverlayHandshake {
		t.Fatalf("underlay_connect must not downgrade overlay_handshake")
	}

	// T78 multi-collector arbitration: stale high-priority must not beat fresh low-priority.
	now := time.Now().UTC()
	staleEmbedded := CollectorSample{
		AgentID: "a-emb", Mode: AgentModeEmbedded, Source: SourceObserved, PathType: PathTypeDERP,
		ObservedAt: now.Add(-10 * time.Minute), Freshness: FreshnessStale, Comparable: true, ValidWindow: true,
	}
	freshLite := CollectorSample{
		AgentID: "a-lite", Mode: AgentModeLite, Source: SourceProbed, PathType: PathTypeDirectIPv4,
		ObservedAt: now, Freshness: FreshnessFresh, Comparable: true, ValidWindow: true,
	}
	dec := ArbitrateCollectorSamples(staleEmbedded, freshLite, 30*time.Second)
	if dec.Winner.AgentID != "a-lite" {
		t.Fatalf("stale embedded wrongly overrode fresh lite: %+v", dec)
	}

	freshEmbeddedConflict := CollectorSample{
		AgentID: "a-emb2", Mode: AgentModeEmbedded, Source: SourceObserved, PathType: PathTypeDERP,
		ObservedAt: now, Freshness: FreshnessFresh, Comparable: true, ValidWindow: true,
	}
	decConflict := ArbitrateCollectorSamples(freshEmbeddedConflict, freshLite, 30*time.Second)
	if decConflict.Outcome != ArbitrationConflict || decConflict.Winner.AgentID != "a-emb2" {
		t.Fatalf("expected conflict with embedded winner, got %+v", decConflict)
	}

	// T78 counter rollover safety.
	d := ComputeCounterDelta(true, 1000, 2000, 10, 20, 120, 50, 2, 1)
	if !d.ResetDetected || d.DeltaTxBytes != 120 || d.DeltaRxBytes != 50 {
		t.Fatalf("counter reset delta incorrect: %+v", d)
	}

	// Idempotency checks.
	if CheckIdempotency("", "abc") != IdempotencyOutcomeNew ||
		CheckIdempotency("abc", "abc") != IdempotencyOutcomeDuplicate ||
		CheckIdempotency("abc", "xyz") != IdempotencyOutcomeConflict {
		t.Fatal("CheckIdempotency failed semantics check")
	}

	// Valid batch encode + decode with T40 redaction.
	ns := NamespaceBinding{
		ServerNodeID: "srv-1", TailnetID: "tn-1", LocalNodeID: "node-1", InstanceID: "inst-1",
	}
	batch := TelemetryBatch{
		SchemaVersion:      CurrentSchemaVersion,
		BatchID:            "b-1",
		IdempotencyKey:     IdempotencyKey{AgentID: "ag-1", InstanceID: "inst-1", SessionID: "sess-1", Sequence: 1},
		TargetNamespaceKey: ns.Key(),
		BootID:             "boot-1",
		Epoch:              1,
		SentAt:             now,
		Node: NodeSnapshot{
			Binding: TailnetBinding{
				ControlURL:  "https://controlplane.tailscale.com",
				TailnetID:   "tn-1",
				NodeID:      "node-1",
				TailnetIPv4: "100.64.0.10",
			},
			AgentMode:    AgentModeEmbedded,
			ProbeMode:    ProbeModePassive,
			Capabilities: DefaultCapabilitiesForMode(AgentModeEmbedded),
			LatestDiagnostic: &DiagnosticSnapshot{
				SnapshotID: "snap-1", BootID: "boot-1", NodeID: "node-1", CapturedAt: now,
				Reporting: ReportingHealthy, Lifecycle: LifecycleRunning,
				Findings: []DiagnosticFinding{{Code: "F1", Severity: SeverityWarn, Summary: "token=tskey-auth-leak"}},
			},
		},
		Events: []Event{{
			SchemaVersion:     CurrentSchemaVersion,
			TailnetID:         "tn-1",
			InstanceID:        "inst-1",
			SessionID:         "sess-1",
			Sequence:          1,
			ObservedAt:        now,
			MonotonicOffsetNS: 100,
			SourceNodeID:      "node-1",
			Event:             EventPathChanged,
			Severity:          SeverityWarn,
			Source:            SourceObserved,
			Confidence:        ConfidenceHigh,
			Path:              &PathTransition{Previous: PathTypeDirectIPv4, Current: PathTypeDERP, DERPRegionID: 900},
			Message:           "Authorization: Bearer obs_agent_secret123",
		}},
	}
	encoded, err := EncodeBatchJSON(&batch)
	if err != nil {
		t.Fatalf("EncodeBatchJSON failed: %v", err)
	}
	if bytes.Contains(encoded, []byte("tskey-auth-leak")) || bytes.Contains(encoded, []byte("obs_agent_secret123")) {
		t.Fatalf("encoded payload leaked secrets: %s", string(encoded))
	}
	decoded, err := DecodeBatchJSON(bytes.NewReader(encoded))
	if err != nil || len(decoded.Events) != 1 || decoded.BatchID != "b-1" {
		t.Fatalf("DecodeBatchJSON failed: %v", err)
	}

	// Retry of the same idempotent batch (new SentAt / ClockExchange) keeps its digest.
	digest1, err := batch.ComputeContentDigest()
	if err != nil {
		t.Fatalf("ComputeContentDigest: %v", err)
	}
	retry := batch
	retry.SentAt = now.Add(3 * time.Second)
	retry.ClockExchange = &ClockExchangeWire{T1: now.Add(3 * time.Second)}
	retry.PayloadSHA256 = "stale"
	digest2, err := retry.ComputeContentDigest()
	if err != nil || digest1 != digest2 {
		t.Fatalf("retry digest drifted: %q vs %q (err=%v)", digest1, digest2, err)
	}
	changed := batch
	changed.Epoch = 2
	if digest3, err := changed.ComputeContentDigest(); err != nil || digest3 == digest1 {
		t.Fatalf("content change must alter digest (err=%v)", err)
	}

	if bytes.Contains(encoded, []byte(`"presence"`)) {
		t.Fatal("absent presence changed the v1 wire payload")
	}
	named := batch
	named.PayloadSHA256 = ""
	named.Node.Presence = NodePresence{MachineName: "desk-1", Online: new(true)}
	named.Node.Peers = []PeerLinkSample{{PeerNodeID: "device", Presence: NodePresence{MachineName: "desk-2", Online: new(false), KeyExpired: true}}}
	rawNames, err := EncodeBatchJSON(&named)
	if err != nil || named.PayloadSHA256 == digest1 || bytes.Contains(rawNames, []byte(`"key_expiry"`)) {
		t.Fatal("presence not included in digest or fabricated expiry timestamp")
	}
	readNames, err := DecodeBatchJSON(bytes.NewReader(rawNames))
	if err != nil || len(readNames.Node.Peers) != 1 || readNames.Node.Peers[0].Presence.Online == nil ||
		*readNames.Node.Peers[0].Presence.Online || !readNames.Node.Peers[0].Presence.KeyExpired {
		t.Fatal("explicit offline or expired flag lost in v1 round trip")
	}
	readNames.Node.Peers[0].Presence.Online = nil
	if digest, err := readNames.ComputeContentDigest(); err != nil || digest == named.PayloadSHA256 {
		t.Fatal("missing and offline must have different digests")
	}
	named.Node.Peers[0].Presence.MachineName = "tskey-private"
	if _, err := EncodeBatchJSON(&named); !errors.Is(err, ErrInvalidBatchPayload) || strings.Contains(err.Error(), "private") {
		t.Fatal("unsafe machine name was accepted or echoed")
	}

	// Trailing data after the batch object is rejected.
	trailing := append(append([]byte{}, encoded...), []byte(` {"x":1}`)...)
	if _, err := DecodeBatchJSON(bytes.NewReader(trailing)); !errors.Is(err, ErrInvalidBatchPayload) {
		t.Fatalf("expected trailing data rejection, got %v", err)
	}
	if _, err := DecodeBatchJSON(bytes.NewReader(append(append([]byte{}, encoded...), '\n', ' '))); err != nil {
		t.Fatalf("trailing whitespace must be accepted: %v", err)
	}

	// Values that merely start with a redaction marker are still redacted (T40).
	if out := RedactSecrets("token=[REDACTED_TSKEY]_realsecretvalue"); strings.Contains(out, "realsecretvalue") {
		t.Fatalf("marker-prefixed secret bypassed redaction: %q", out)
	}

	// Zip-bomb limit enforcement.
	oversized := bytes.Repeat([]byte("a"), MaxUncompressedBatchBytes+10)
	if _, err := DecodeBatchJSON(bytes.NewReader(oversized)); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge for oversized payload, got %v", err)
	}
	// Too many events.
	tooMany := batch
	tooMany.Events = make([]Event, MaxBatchEvents+1)
	if _, err := EncodeBatchJSON(&tooMany); !errors.Is(err, ErrBatchTooManyEvents) {
		t.Fatalf("expected ErrBatchTooManyEvents, got %v", err)
	}
}

func TestConfigDecouplingAndInboundGuardrails(t *testing.T) {
	t.Parallel()

	// 1. observer.enabled: false MUST NOT break valid T81 inbound forwarding.
	cfgDisabledObserver := EmbeddedTailscaleConfig{
		ProxyName: "ts-exit",
		Observer: ObserverConfig{
			Enabled: false,
		},
		Inbounds: []InboundForwardRule{
			{Name: "web", Protocol: "tcp", ListenPort: 8080, Target: "127.0.0.1:3000", MaxConcurrent: 64},
			{Name: "rpc", Protocol: "tcp", ListenPort: 9090, Target: "[::1]:9000"},
		},
	}
	if err := cfgDisabledObserver.Validate(); err != nil {
		t.Fatalf("disabled observer should leave valid inbounds intact: %v", err)
	}
	rules, err := cfgDisabledObserver.EffectiveInboundRules()
	if err != nil || len(rules) != 2 {
		t.Fatalf("EffectiveInboundRules failed with observer disabled: %v (len=%d)", err, len(rules))
	}
	if active, err := cfgDisabledObserver.IsObserverActive(); err != nil || active {
		t.Fatalf("expected observer inactive without error, got active=%v err=%v", active, err)
	}

	// 2. observer.enabled: true MUST work cleanly even with zero inbounds configured.
	cfgObserverOnly := EmbeddedTailscaleConfig{
		ProxyName: "ts-obs",
		Binding: TailnetBinding{
			ControlURL:  "https://controlplane.tailscale.com",
			TailnetID:   "tn-1",
			NodeID:      "node-1",
			TailnetIPv4: "100.64.0.5",
		},
		Credentials: CredentialInput{
			Token: NewSecretString("obs_tok_valid"),
		},
		Observer: ObserverConfig{
			Enabled:          true,
			Mode:             AgentModeEmbedded,
			ServerBaseURL:    "http://100.64.0.1:8080",
			AllowTailnetHTTP: true,
		},
	}
	if err := cfgObserverOnly.Validate(); err != nil {
		t.Fatalf("valid Scheme A observer-only config failed: %v", err)
	}

	// 3. Credential mutual exclusion.
	badCred := cfgObserverOnly
	badCred.Credentials.BootstrapToken = NewSecretString("obs_boot_conflict")
	if err := badCred.Validate(); !errors.Is(err, ErrConflictingCredentials) {
		t.Fatalf("expected ErrConflictingCredentials, got %v", err)
	}

	// 4. Anti-plaintext HTTP on public URL & FakeIP rejection.
	badHTTP := ObserverConfig{
		Enabled:          true,
		ServerBaseURL:    "http://203.0.113.10:8080",
		AllowTailnetHTTP: true,
	}
	if err := badHTTP.Validate(); !errors.Is(err, ErrInsecureTransportConfig) {
		t.Fatalf("expected ErrInsecureTransportConfig on public HTTP, got %v", err)
	}
	badFakeIP := ObserverConfig{
		Enabled:         true,
		ServerBaseURL:   "https://observer.example.com",
		ServerTailnetIP: "198.18.0.2",
	}
	if err := badFakeIP.Validate(); !errors.Is(err, ErrFakeIPForbidden) {
		t.Fatalf("expected ErrFakeIPForbidden, got %v", err)
	}

	// 5. T81 / AT35 inbound guardrails.
	badInboundCases := []struct {
		name string
		rule InboundForwardRule
		want error
	}{
		{"allow_lan", InboundForwardRule{Protocol: "tcp", ListenPort: 80, Target: "127.0.0.1:8080", AllowLAN: true}, ErrInboundAllowLANForbidden},
		{"funnel", InboundForwardRule{Protocol: "tcp", ListenPort: 443, Target: "127.0.0.1:8443", ListenFunnel: true}, ErrInboundFunnelForbidden},
		{"udp_proto", InboundForwardRule{Protocol: "udp", ListenPort: 5353, Target: "127.0.0.1:5353"}, ErrInvalidInboundConfig},
		{"hostname_localhost", InboundForwardRule{Protocol: "tcp", ListenPort: 8080, Target: "localhost:8080"}, ErrInvalidInboundConfig},
		{"lan_target", InboundForwardRule{Protocol: "tcp", ListenPort: 8080, Target: "192.168.1.50:8080"}, ErrInvalidInboundConfig},
		{"tailnet_target", InboundForwardRule{Protocol: "tcp", ListenPort: 8080, Target: "100.64.0.2:8080"}, ErrInvalidInboundConfig},
		{"fakeip_target", InboundForwardRule{Protocol: "tcp", ListenPort: 8080, Target: "198.18.0.1:8080"}, ErrFakeIPForbidden},
	}
	for _, tc := range badInboundCases {
		if err := tc.rule.Validate(); !errors.Is(err, tc.want) {
			t.Errorf("%s: expected %v, got %v", tc.name, tc.want, err)
		}
	}

	// Duplicate listen_port guard.
	dupErr := ValidateInboundRules([]InboundForwardRule{
		{Protocol: "tcp", ListenPort: 8080, Target: "127.0.0.1:3000"},
		{Protocol: "tcp", ListenPort: 8080, Target: "127.0.0.1:3001"},
	})
	if !errors.Is(dupErr, ErrDuplicateInboundPort) {
		t.Fatalf("expected ErrDuplicateInboundPort, got %v", dupErr)
	}
}

func TestClockEstimatorConcurrentRace(t *testing.T) {
	t.Parallel()
	fc := NewFakeClock(time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC))
	est := NewClockEstimator(fc, DefaultClockConfig())
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				base := fc.Now()
				if _, err := est.RecordExchange(ExchangeSample{
					T1: base,
					T2: base.Add(15 * time.Millisecond),
					T3: base.Add(20 * time.Millisecond),
					T4: base.Add(30 * time.Millisecond),
				}); err != nil {
					t.Errorf("RecordExchange: %v", err)
				}
				_ = est.Estimate()
				_ = est.EvaluateEventTime(base, base.Add(time.Millisecond), int64(i+1))
			}
		}(g)
	}
	wg.Wait()
	fc.Advance(time.Second) // samples' T4 lie in the future of the frozen clock
	if !est.Estimate().HasEstimate {
		t.Fatal("expected estimate after valid exchanges")
	}
	est.Reset()
	if est.Estimate().HasEstimate {
		t.Fatal("Reset must discard all samples (T73/T77 target isolation)")
	}
}

func TestEnumsCapabilitiesAndKeyValidationCoverage(t *testing.T) {
	t.Parallel()

	// Enum IsValid coverage (valid + invalid).
	for _, pt := range []PathType{PathTypeDirectIPv4, PathTypeDirectIPv6, PathTypeDERP, PathTypePeerRelay, PathTypeMixed, PathTypeUnknown} {
		if !pt.IsValid() || NormalizeUpstreamPathType(string(pt)) != pt {
			t.Fatalf("PathType validation failed for %q", pt)
		}
	}
	if PathType("bogus").IsValid() || NormalizeUpstreamPathType("bogus") != PathTypeUnknown ||
		NormalizeUpstreamPathType("peer_relay_ipv4") != PathTypePeerRelay {
		t.Fatal("unexpected invalid PathType acceptance")
	}

	for _, a := range []ActivityState{ActivityActive, ActivityIdle, ActivityNegotiating, ActivityUnknown} {
		if !a.IsValid() {
			t.Fatalf("ActivityState invalid: %q", a)
		}
	}
	if ActivityState("bad").IsValid() {
		t.Fatal("invalid ActivityState accepted")
	}

	for _, r := range []ReachabilityState{ReachabilityReachable, ReachabilityTimeout, ReachabilityUnreachable, ReachabilityUntested} {
		if !r.IsValid() {
			t.Fatalf("ReachabilityState invalid: %q", r)
		}
	}
	if ReachabilityState("bad").IsValid() {
		t.Fatal("invalid ReachabilityState accepted")
	}

	for _, l := range []LifecycleState{LifecycleRunning, LifecycleStopped, LifecycleReloading, LifecycleSuspended, LifecycleSuspendedSuspected, LifecycleUnknown} {
		if !l.IsValid() {
			t.Fatalf("LifecycleState invalid: %q", l)
		}
	}
	if LifecycleState("bad").IsValid() {
		t.Fatal("invalid LifecycleState accepted")
	}

	for _, rep := range []ReportingState{ReportingHealthy, ReportingUnavailable, ReportingUnknown} {
		if !rep.IsValid() {
			t.Fatalf("ReportingState invalid: %q", rep)
		}
	}
	if ReportingState("bad").IsValid() {
		t.Fatal("invalid ReportingState accepted")
	}

	for _, f := range []FreshnessState{FreshnessFresh, FreshnessStale, FreshnessMissing} {
		if !f.IsValid() {
			t.Fatalf("FreshnessState invalid: %q", f)
		}
	}
	if FreshnessState("bad").IsValid() {
		t.Fatal("invalid FreshnessState accepted")
	}

	for _, s := range []EvidenceSource{SourceObserved, SourceProbed, SourceInferred, SourceConfigured, SourceUnknown} {
		if !s.IsValid() {
			t.Fatalf("EvidenceSource invalid: %q", s)
		}
	}
	if EvidenceSource("bad").IsValid() {
		t.Fatal("invalid EvidenceSource accepted")
	}

	for _, m := range []AgentMode{AgentModeLite, AgentModeFull, AgentModeEmbedded} {
		if !m.IsValid() {
			t.Fatalf("AgentMode invalid: %q", m)
		}
		caps := DefaultCapabilitiesForMode(m)
		if !caps.CanReadPathKind {
			t.Fatalf("expected CanReadPathKind for mode %q", m)
		}
	}
	if AgentMode("unknown").IsValid() || DefaultCapabilitiesForMode("unknown") != (Capabilities{}) {
		t.Fatal("unexpected unknown AgentMode result")
	}

	for _, pm := range []ProbeMode{ProbeModePassive, ProbeModeAdaptive, ProbeModeSurvey} {
		if !pm.IsValid() {
			t.Fatalf("ProbeMode invalid: %q", pm)
		}
	}
	if ProbeMode("bad").IsValid() {
		t.Fatal("invalid ProbeMode accepted")
	}

	sevs := []Severity{SeverityDebug, SeverityInfo, SeverityWarn, SeverityError, SeverityCritical}
	for i, sv := range sevs {
		if !sv.IsValid() || sv.Priority() != i+1 {
			t.Fatalf("Severity mismatch for %q", sv)
		}
	}
	if Severity("unknown").IsValid() || Severity("unknown").Priority() != 0 {
		t.Fatal("invalid Severity mismatch")
	}

	if !ArbitrationCauseNone.IsValid() || ArbitrationCause("bad").IsValid() {
		t.Fatal("ArbitrationCause validation mismatch")
	}

	// IdempotencyKey, CounterDedupKey, TailnetBinding, NamespaceBinding checks.
	idk := IdempotencyKey{AgentID: "a1", InstanceID: "i1", SessionID: "s1", Sequence: 7}
	if err := idk.Validate(); err != nil || idk.String() != "a1/i1/s1/7" {
		t.Fatalf("IdempotencyKey mismatch: %v %q", err, idk.String())
	}
	if err := (IdempotencyKey{}).Validate(); !errors.Is(err, ErrInvalidIdempotencyKey) {
		t.Fatalf("expected ErrInvalidIdempotencyKey, got %v", err)
	}

	cdk := CounterDedupKey{CounterSourceID: "cs1", BootGeneration: 2, PeerID: "p1", Direction: "rx", PathType: PathTypeDERP, Layer: "overlay"}
	if err := cdk.Validate(); err != nil || !strings.Contains(cdk.String(), "cs1|2|p1|rx|derp|overlay") {
		t.Fatalf("CounterDedupKey mismatch: %v %q", err, cdk.String())
	}
	for _, bad := range []CounterDedupKey{
		{PeerID: "p1", Direction: "tx", PathType: PathTypeDERP, Layer: "overlay"},
		{CounterSourceID: "cs1", PeerID: "p1", Direction: "sideways", PathType: PathTypeDERP, Layer: "overlay"},
		{CounterSourceID: "cs1", PeerID: "p1", Direction: "tx", PathType: PathType("bad"), Layer: "overlay"},
		{CounterSourceID: "cs1", PeerID: "p1", Direction: "tx", PathType: PathTypeDERP, Layer: ""},
	} {
		if err := bad.Validate(); !errors.Is(err, ErrInvalidCounterDedupKey) {
			t.Fatalf("expected ErrInvalidCounterDedupKey for %+v, got %v", bad, err)
		}
	}

	tb := TailnetBinding{
		ControlURL:  "HTTPS://ControlPlane.Tailscale.com/",
		TailnetID:   "tn-1",
		NodeID:      "node-1",
		TailnetIPv6: "fd7a:115c:a1e0::10",
	}
	if err := tb.Validate(); err != nil || tb.BindingKey() != "https://controlplane.tailscale.com|tn-1" {
		t.Fatalf("TailnetBinding mismatch: %v %q", err, tb.BindingKey())
	}
	if err := (NamespaceBinding{}).Validate(); !errors.Is(err, ErrInvalidTailnetBinding) {
		t.Fatalf("expected ErrInvalidTailnetBinding on empty NamespaceBinding, got %v", err)
	}

	// Sanitize nil guards & long UTF-8 field clamp.
	var nilProbe *RTTProbeSample
	var nilUnderlay *UnderlayRecord
	var nilFinding *DiagnosticFinding
	var nilNode *NodeSnapshot
	var nilEvent *Event
	var nilBatch *TelemetryBatch
	nilProbe.Sanitize()
	nilUnderlay.Sanitize()
	nilFinding.Sanitize()
	nilNode.Sanitize()
	nilEvent.Sanitize()
	nilBatch.Sanitize()

	longRune := strings.Repeat("界", MaxFieldLength) // 3 bytes * MaxFieldLength
	clamped := clampAndRedact(longRune)
	if len(clamped) > MaxFieldLength {
		t.Fatalf("expected UTF-8 clamped length <= %d, got %d", MaxFieldLength, len(clamped))
	}

	// DecodeBatchJSON error paths.
	if _, err := DecodeBatchJSON(nil); !errors.Is(err, ErrInvalidBatchPayload) {
		t.Fatalf("expected nil reader error")
	}
	if _, err := DecodeBatchJSON(strings.NewReader("   ")); !errors.Is(err, ErrInvalidBatchPayload) {
		t.Fatalf("expected empty payload error")
	}
	if _, err := DecodeBatchJSON(strings.NewReader(`{"unknown_field":1}`)); !errors.Is(err, ErrInvalidBatchPayload) {
		t.Fatalf("expected unknown field error")
	}

	// Credential Scrub & ObserverConfig active validation.
	cred := CredentialInput{
		Token:            NewSecretString("obs_tok_123"),
		TailscaleAuthKey: NewSecretString("tskey-auth-123"),
	}
	cred.Scrub()
	if cred.Token.IsSet() || cred.TailscaleAuthKey.IsSet() {
		t.Fatal("CredentialInput.Scrub did not clear secrets")
	}

	cfgValid := EmbeddedTailscaleConfig{
		ProxyName:   "p",
		Credentials: CredentialInput{BootstrapToken: NewSecretString("obs_boot_1")},
		Observer:    ObserverConfig{Enabled: true, ServerBaseURL: "https://observer.example.com"},
	}
	if ok, err := cfgValid.IsObserverActive(); err != nil || !ok {
		t.Fatalf("IsObserverActive failed: ok=%v err=%v", ok, err)
	}

	// Clock quarantine cap & exchange rejection coverage.
	fc := NewFakeClock(time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC))
	smallEst := NewClockEstimator(fc, ClockConfig{
		MaxSamples:         2,
		MaxQuarantineSize:  2,
		MaxPrimaryViewSize: 2,
		MaxValidRTT:        50 * time.Millisecond,
	})
	now := fc.Now()
	if m := ComputeExchange(ExchangeSample{}, 0); m.Valid || m.RejectReason != "missing_timestamp" {
		t.Fatalf("expected missing_timestamp, got %+v", m)
	}
	if m := ComputeExchange(ExchangeSample{T1: now, T2: now.Add(time.Second), T3: now.Add(time.Second), T4: now.Add(200 * time.Millisecond)}, 50*time.Millisecond); m.Valid || m.RejectReason != "rtt_exceeds_max" {
		t.Fatalf("expected rtt_exceeds_max, got %+v", m)
	}
	// Overflow quarantine cap to verify QuarantineDroppedCount().
	for i := 0; i < 4; i++ {
		_ = smallEst.EvaluateEventTime(time.Time{}, now, int64(i))
	}
	if smallEst.QuarantineDroppedCount() != 2 {
		t.Fatalf("expected QuarantineDroppedCount == 2, got %d", smallEst.QuarantineDroppedCount())
	}
	// Exceed primary view cap.
	for i := 0; i < 3; i++ {
		_ = smallEst.EvaluateEventTime(now, now, int64(i))
	}
	if len(smallEst.PrimaryEvents()) != 2 {
		t.Fatalf("expected bounded primary view size 2, got %d", len(smallEst.PrimaryEvents()))
	}
}
