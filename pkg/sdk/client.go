package sdk

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const (
	defaultBatchPath         = "/api/v1/telemetry/batch"
	defaultAdaptiveCooldown  = 30 * time.Second
	defaultAdaptiveWindow    = 1 * time.Minute
	defaultAdaptiveMaxProbes = 10
	defaultSurveyWindow      = 1 * time.Minute
	defaultSurveyMaxProbes   = 60
	defaultSurveyMaxDuration = 5 * time.Minute
)

var (
	// ErrTargetNotConfigured indicates telemetry operations attempted before SwitchTarget.
	ErrTargetNotConfigured = errors.New("target isolated client has no active target")
	// ErrEpochMismatch indicates a late operation/ack belonging to a superseded target epoch.
	ErrEpochMismatch = errors.New("target epoch mismatch (stale target fenced)")
	// ErrProbeDenied indicates an active probe was vetoed by local ProbeGovernance (T79).
	ErrProbeDenied = errors.New("active probe rejected by local governance policy")
	// ErrUploaderScrubbed indicates SendBatch on an uploader whose credentials were scrubbed.
	ErrUploaderScrubbed = errors.New("uploader credentials scrubbed (superseded target)")
)

// Uploader freezes docs/ARCHITECTURE.md §5's telemetry upload contract.
type Uploader interface {
	SendBatch(ctx context.Context, batch protocol.TelemetryBatch) (protocol.BatchAck, error)
}

// UploadError describes a sanitized HTTP upload failure preserving AT13/PROTOCOL §6.2 semantics.
type UploadError struct {
	StatusCode int
	Kind       FailureKind
	RetryAfter time.Duration
	Message    string
}

func (e *UploadError) Error() string {
	return fmt.Sprintf("telemetry upload failed (status=%d kind=%s): %s", e.StatusCode, e.Kind, e.Message)
}

// HTTPUploaderConfig configures HTTPUploader.
type HTTPUploaderConfig struct {
	// PrivateClientVersion is the Observer version of the process that
	// captured this sample. Leave empty when replaying a previous session.
	PrivateClientVersion string
	// PrivateSampleSeconds describes this live snapshot's client timer.
	// Zero omits it. It is never part of the durable batch or public fallback.
	PrivateSampleSeconds int
	Client               *VerifiedHTTPClient
	EndpointPath         string
	Credentials          protocol.CredentialInput
	ResolveTokenRef      func(ctx context.Context, ref string) (protocol.SecretString, error)
	UseGzip              bool
	Clock                protocol.Clock
	ClockEstimator       *protocol.ClockEstimator
}

// HTTPUploader sends gzip-optional TelemetryBatch payloads via a VerifiedHTTPClient
// and updates T77 two-way clock estimation from server BatchAck timestamps.
type HTTPUploader struct {
	clientVersion string
	sampleSeconds int
	client        *VerifiedHTTPClient
	endpointURL   string
	useGzip       bool
	clock         protocol.Clock
	estimator     *protocol.ClockEstimator

	mu              sync.Mutex
	scrubbed        bool
	creds           protocol.CredentialInput
	resolveTokenRef func(ctx context.Context, ref string) (protocol.SecretString, error)

	clockRejects atomic.Uint64
}

// Scrub permanently clears in-memory credentials. Any later SendBatch fails with
// ErrUploaderScrubbed so an uploader of a superseded target can never reuse old
// credentials (PRD T73, AT24).
func (u *HTTPUploader) Scrub() {
	if u == nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.scrubbed = true
	u.creds.Scrub()
	u.resolveTokenRef = nil
}

// ClockExchangeRejectCount reports how many server clock exchanges were rejected
// by the T77 estimator (invalid RTT, ordering, or bounds).
func (u *HTTPUploader) ClockExchangeRejectCount() uint64 {
	if u == nil {
		return 0
	}
	return u.clockRejects.Load()
}

// NewHTTPUploader creates a validated HTTPUploader enforcing mutually exclusive credentials.
func NewHTTPUploader(cfg HTTPUploaderConfig) (*HTTPUploader, error) {
	if cfg.Client == nil || cfg.Client.BaseURL == nil || cfg.Client.HTTPClient == nil {
		return nil, fmt.Errorf("%w: VerifiedHTTPClient is required", ErrInvalidDialPolicy)
	}
	if n := cfg.PrivateSampleSeconds; n != 0 && (cfg.Client.Channel != ChannelVerifiedTailnet || (n != 10 && n != 15 && n != 30)) {
		return nil, fmt.Errorf("%w: unsupported sampling interval or channel", ErrInvalidDialPolicy)
	}
	if v := cfg.PrivateClientVersion; v != "" && (cfg.Client.Channel != ChannelVerifiedTailnet || !protocol.ValidObserverVersion(v)) {
		return nil, fmt.Errorf("%w: invalid private client version or channel", ErrInvalidDialPolicy)
	}
	if err := cfg.Credentials.Validate(true); err != nil {
		return nil, err
	}
	mode, err := cfg.Credentials.Mode()
	if err != nil {
		return nil, err
	}
	if mode == protocol.CredentialModeTokenRef && cfg.ResolveTokenRef == nil {
		return nil, fmt.Errorf("%w: ResolveTokenRef callback is required for token_ref mode", protocol.ErrMissingCredentials)
	}

	path := strings.TrimSpace(cfg.EndpointPath)
	if path == "" {
		path = defaultBatchPath
	}
	refURL, err := url.Parse(path)
	if err != nil {
		return nil, fmt.Errorf("invalid endpoint path: %w", err)
	}
	targetURL := cfg.Client.BaseURL.ResolveReference(refURL)

	clk := cfg.Clock
	if clk == nil {
		clk = protocol.RealClock{}
	}

	return &HTTPUploader{
		clientVersion:   cfg.PrivateClientVersion,
		sampleSeconds:   cfg.PrivateSampleSeconds,
		client:          cfg.Client,
		endpointURL:     targetURL.String(),
		creds:           cfg.Credentials,
		resolveTokenRef: cfg.ResolveTokenRef,
		useGzip:         cfg.UseGzip,
		clock:           clk,
		estimator:       cfg.ClockEstimator,
	}, nil
}

// SendBatch uploads a single TelemetryBatch, enforcing byte caps, status handling
// (200/202, 401/403, 409, 429/5xx), and recording two-way T77 clock exchanges.
func (u *HTTPUploader) SendBatch(ctx context.Context, batch protocol.TelemetryBatch) (protocol.BatchAck, error) {
	return u.sendBatch(ctx, batch, nil)
}

func (u *HTTPUploader) sendBatch(ctx context.Context, batch protocol.TelemetryBatch, feedback *privateFeedback) (protocol.BatchAck, error) {
	u.mu.Lock()
	scrubbed := u.scrubbed
	u.mu.Unlock()
	if scrubbed {
		return protocol.BatchAck{}, ErrUploaderScrubbed
	}
	t1 := u.clock.Now()
	batch.SentAt = t1
	// Replace the copy's clock value, never caller-owned or replayed data.
	batch.ClockExchange = &protocol.ClockExchangeWire{T1: t1}

	rawJSON, err := protocol.EncodeBatchJSON(&batch)
	if err != nil {
		return protocol.BatchAck{}, err
	}

	var bodyBytes []byte
	contentEncoding := ""
	if u.useGzip {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		if _, err := gz.Write(rawJSON); err != nil {
			return protocol.BatchAck{}, errors.Join(
				fmt.Errorf("gzip telemetry batch: %w", err),
				gz.Close(),
			)
		}
		if err := gz.Close(); err != nil {
			return protocol.BatchAck{}, fmt.Errorf("finalize gzip batch: %w", err)
		}
		if buf.Len() > protocol.MaxCompressedBatchBytes {
			return protocol.BatchAck{}, fmt.Errorf("%w: compressed batch %d exceeds %d",
				protocol.ErrPayloadTooLarge, buf.Len(), protocol.MaxCompressedBatchBytes)
		}
		bodyBytes = buf.Bytes()
		contentEncoding = "gzip"
	} else {
		if len(rawJSON) > protocol.MaxCompressedBatchBytes {
			return protocol.BatchAck{}, fmt.Errorf("%w: uncompressed batch %d exceeds %d",
				protocol.ErrPayloadTooLarge, len(rawJSON), protocol.MaxCompressedBatchBytes)
		}
		bodyBytes = rawJSON
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.endpointURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return protocol.BatchAck{}, protocol.RedactError(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "tailnet-observer-sdk/1")
	versions := u.clientVersion != "" && u.client.Channel == ChannelVerifiedTailnet
	if versions {
		req.Header.Set(protocol.ClientVersionHeader, u.clientVersion)
		if feedback != nil {
			if feedback.queue != nil {
				req.Header.Set(protocol.QueueHealthHeader, feedback.queue.HeaderValue())
			}
			if value := feedback.previous.header(u.endpointURL, batch, t1); value != "" {
				req.Header.Set(protocol.ClockReceiptHeader, value)
			}
		}
	}
	if u.sampleSeconds != 0 && u.client.Channel == ChannelVerifiedTailnet &&
		(batch.Node.AgentMode == protocol.AgentModeLite || batch.Node.AgentMode == protocol.AgentModeFull) {
		req.Header.Set("X-Observer-Sample-Seconds", strconv.Itoa(u.sampleSeconds))
	}
	if contentEncoding != "" {
		req.Header.Set("Content-Encoding", contentEncoding)
	}

	tokenSecret, authHeaderPrefix, err := u.resolveBearerSecret(ctx)
	if err != nil {
		return protocol.BatchAck{}, err
	}
	defer func() { tokenSecret = "" }()
	if tokenSecret != "" {
		req.Header.Set("Authorization", "Bearer "+tokenSecret)
		if authHeaderPrefix != "" {
			req.Header.Set("X-Observer-Credential-Mode", authHeaderPrefix)
		}
	}

	resp, err := u.client.HTTPClient.Do(req)
	t4 := u.clock.Now()
	if err != nil {
		return protocol.BatchAck{}, protocol.RedactError(err, tokenSecret)
	}
	// Error pages can contain arbitrary business data. Classify by status
	// before reading any body, even on an oversized or interrupted reply.
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		failure := &UploadError{StatusCode: resp.StatusCode, Message: "batch rejected"}
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			failure.Kind = FailureAuthRejected
		case http.StatusConflict:
			failure.Kind = FailureConflict
		default:
			failure.Kind = FailureServerTransient
			failure.RetryAfter = parseRetryAfter(resp.Header.Get("Retry-After"))
		}
		if err := resp.Body.Close(); err != nil {
			failure.Message = "batch rejected, response interrupted"
		}
		return protocol.BatchAck{}, failure
	}
	respBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, protocol.MaxUncompressedBatchBytes+1))
	closeErr := resp.Body.Close()
	if err := errors.Join(readErr, closeErr); err != nil {
		return protocol.BatchAck{}, protocol.RedactError(fmt.Errorf("read batch response: %w", err), tokenSecret)
	}
	if len(respBytes) > protocol.MaxUncompressedBatchBytes {
		return protocol.BatchAck{}, protocol.ErrPayloadTooLarge
	}

	var ack protocol.BatchAck
	if err := json.Unmarshal(respBytes, &ack); err != nil {
		return protocol.BatchAck{}, errors.New("invalid batch acknowledgement")
	}
	if versions {
		ack.ServerVersion = protocol.ReportedVersion(resp.Header.Values(protocol.ServerVersionHeader))
		h := resp.Header.Values(protocol.RelaysHeader)
		ack.RelaysV1 = len(h) == 1 && h[0] == "1" && ack.QuarantinedCount == 0 && batch.Node.AgentMode == protocol.AgentModeFull
	}
	if versions && feedback != nil {
		feedback.next = privateReceipt(u.endpointURL, batch, ack, t1, t4)
	}
	if u.estimator != nil && ack.ClockExchange != nil {
		if !matchesExchange(batch, ack, t1, t4) {
			u.clockRejects.Add(1)
			return ack, nil
		}
		sample := protocol.ExchangeSample{
			T1: t1,
			T2: ack.ClockExchange.T2,
			T3: ack.ClockExchange.T3,
			T4: t4,
		}
		if _, recErr := u.estimator.RecordExchange(sample); recErr != nil {
			// Invalid exchanges are counted, never fabricated into estimates (T77).
			u.clockRejects.Add(1)
		}
	}
	return ack, nil

}

func (u *HTTPUploader) resolveBearerSecret(ctx context.Context) (secret string, modeLabel string, err error) {
	u.mu.Lock()
	if u.scrubbed {
		u.mu.Unlock()
		return "", "", ErrUploaderScrubbed
	}
	creds := u.creds
	resolve := u.resolveTokenRef
	u.mu.Unlock()

	mode, err := creds.Mode()
	if err != nil {
		return "", "", err
	}
	switch mode {
	case protocol.CredentialModeToken:
		return creds.Token.Value(), string(protocol.CredentialModeToken), nil
	case protocol.CredentialModeBootstrapToken:
		return creds.BootstrapToken.Value(), string(protocol.CredentialModeBootstrapToken), nil
	case protocol.CredentialModeTokenRef:
		if resolve == nil {
			return "", "", protocol.ErrMissingCredentials
		}
		sec, err := resolve(ctx, creds.TokenRef)
		if err != nil {
			return "", "", protocol.RedactError(err)
		}
		if !sec.IsSet() {
			return "", "", protocol.ErrMissingCredentials
		}
		return sec.Value(), string(protocol.CredentialModeTokenRef), nil
	default:
		return "", "", protocol.ErrMissingCredentials
	}
}

func parseRetryAfter(raw string) time.Duration {
	secs, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || secs <= 0 {
		return 0
	}
	return time.Duration(secs) * time.Second
}

// ProbeGovernancePolicy tunes PRD §6.5.1 / T79 / AT31 local active probing limits.
type ProbeGovernancePolicy struct {
	InitialMode                protocol.ProbeMode
	PeerCooldown               time.Duration
	AdaptiveWindow             time.Duration
	AdaptiveMaxProbesPerWindow int
	SurveyWindow               time.Duration
	SurveyMaxProbesPerWindow   int
	SurveyMaxDuration          time.Duration
	Clock                      protocol.Clock
}

func (p ProbeGovernancePolicy) withDefaults() ProbeGovernancePolicy {
	if !p.InitialMode.IsValid() {
		p.InitialMode = protocol.ProbeModePassive
	}
	if p.PeerCooldown <= 0 {
		p.PeerCooldown = defaultAdaptiveCooldown
	}
	if p.AdaptiveWindow <= 0 {
		p.AdaptiveWindow = defaultAdaptiveWindow
	}
	if p.AdaptiveMaxProbesPerWindow <= 0 {
		p.AdaptiveMaxProbesPerWindow = defaultAdaptiveMaxProbes
	}
	if p.SurveyWindow <= 0 {
		p.SurveyWindow = defaultSurveyWindow
	}
	if p.SurveyMaxProbesPerWindow <= 0 {
		p.SurveyMaxProbesPerWindow = defaultSurveyMaxProbes
	}
	if p.SurveyMaxDuration <= 0 {
		p.SurveyMaxDuration = defaultSurveyMaxDuration
	}
	if p.Clock == nil {
		p.Clock = protocol.RealClock{}
	}
	return p
}

// ProbeDecision reports whether an active probe was allowed and the effective ProbeMode.
type ProbeDecision struct {
	Allowed        bool
	EffectiveMode  protocol.ProbeMode
	Reason         string
	AutoDowngraded bool
}

// ProbeGovernance enforces PRD §6.5.1 / T79 / AT31 constraints:
//   - Passive: blocks background active probes; permits bounded manual probes.
//   - Adaptive: rate-limited per-peer cooldown + sliding window cap.
//   - Survey: explicit bounded burst with mandatory timeout auto-downgrade to Passive.
type ProbeGovernance struct {
	mu            sync.Mutex
	policy        ProbeGovernancePolicy
	mode          protocol.ProbeMode
	surveyStarted time.Time
	peerLastProbe map[string]time.Time
	windowStamps  []time.Time
}

// NewProbeGovernance constructs a ProbeGovernance controller defaulting to Passive.
func NewProbeGovernance(policy ProbeGovernancePolicy) *ProbeGovernance {
	cfg := policy.withDefaults()
	var surveyStart time.Time
	if cfg.InitialMode == protocol.ProbeModeSurvey {
		surveyStart = cfg.Clock.Now()
	}
	return &ProbeGovernance{
		policy:        cfg,
		mode:          cfg.InitialMode,
		surveyStarted: surveyStart,
		peerLastProbe: make(map[string]time.Time),
	}
}

// EffectiveMode returns the current probe mode, applying Survey TTL expiration.
func (g *ProbeGovernance) EffectiveMode() protocol.ProbeMode {
	now := g.policy.Clock.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.expireSurveyLocked(now)
	return g.mode
}

// SetMode switches active probe mode; returns ErrProbeDenied if invalid.
func (g *ProbeGovernance) SetMode(mode protocol.ProbeMode) error {
	if !mode.IsValid() {
		return fmt.Errorf("%w: invalid probe mode %q", ErrProbeDenied, mode)
	}
	now := g.policy.Clock.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.mode = mode
	if mode == protocol.ProbeModeSurvey {
		g.surveyStarted = now
	} else {
		g.surveyStarted = time.Time{}
	}
	return nil
}

// CheckProbe previews the local decision without charging a session. It is
// useful before reserving a durable budget. A positive preview is never a
// permit: the caller must still use AllowProbe before launching the request.
func (g *ProbeGovernance) CheckProbe(peerNodeID string, manual bool) ProbeDecision {
	return g.decide(peerNodeID, manual, false)
}

// AllowProbe checks and charges a session atomically.
func (g *ProbeGovernance) AllowProbe(peerNodeID string, manual bool) ProbeDecision {
	return g.decide(peerNodeID, manual, true)
}

func (g *ProbeGovernance) decide(peerNodeID string, manual, charge bool) ProbeDecision {
	now := g.policy.Clock.Now()
	g.mu.Lock()
	defer g.mu.Unlock()

	downgraded := g.expireSurveyLocked(now)

	if g.mode == protocol.ProbeModePassive && !manual {
		return ProbeDecision{
			Allowed:        false,
			EffectiveMode:  g.mode,
			Reason:         "passive_mode_blocks_background_probe",
			AutoDowngraded: downgraded,
		}
	}

	if last, ok := g.peerLastProbe[peerNodeID]; ok && now.Sub(last) < g.policy.PeerCooldown {
		return ProbeDecision{
			Allowed:        false,
			EffectiveMode:  g.mode,
			Reason:         "peer_cooldown_active",
			AutoDowngraded: downgraded,
		}
	}

	win := g.policy.AdaptiveWindow
	maxProbes := g.policy.AdaptiveMaxProbesPerWindow
	if g.mode == protocol.ProbeModeSurvey {
		win = g.policy.SurveyWindow
		maxProbes = g.policy.SurveyMaxProbesPerWindow
	}

	// A short Survey window cannot erase the longer Adaptive budget.
	retain := max(g.policy.AdaptiveWindow, g.policy.SurveyWindow)
	kept := g.windowStamps[:0]
	active := 0
	for _, ts := range g.windowStamps {
		if now.Sub(ts) < retain {
			kept = append(kept, ts)
		}
		if now.Sub(ts) < win {
			active++
		}
	}
	g.windowStamps = kept

	if active >= maxProbes {
		return ProbeDecision{
			Allowed:        false,
			EffectiveMode:  g.mode,
			Reason:         "probe_window_budget_exhausted",
			AutoDowngraded: downgraded,
		}
	}

	if charge {
		for peer, last := range g.peerLastProbe {
			if now.Sub(last) >= g.policy.PeerCooldown {
				delete(g.peerLastProbe, peer)
			}
		}
		g.peerLastProbe[peerNodeID] = now
		g.windowStamps = append(g.windowStamps, now)
	}
	return ProbeDecision{
		Allowed:        true,
		EffectiveMode:  g.mode,
		Reason:         "allowed",
		AutoDowngraded: downgraded,
	}
}

func (g *ProbeGovernance) expireSurveyLocked(now time.Time) bool {
	if g.mode != protocol.ProbeModeSurvey {
		return false
	}
	if !g.surveyStarted.IsZero() && now.Sub(g.surveyStarted) >= g.policy.SurveyMaxDuration {
		g.mode = protocol.ProbeModePassive
		g.surveyStarted = time.Time{}
		return true
	}
	return false
}

// TargetIsolatedClient strictly binds credentials, offline queues, HTTP client connections,
// and epoch fencing to one NamespaceBinding at a time (PRD T73, AT24; PROTOCOL.md §4).
//
// Calling SwitchTarget seals the old queue, cancels in-flight context, scrubs old in-memory
// credentials, drains pooled HTTP sockets, and increments Epoch so delayed responses or
// acknowledgements can never affect the new target's queue or reuse old credentials.
type TargetIsolatedClient struct {
	clock     protocol.Clock
	estimator *protocol.ClockEstimator

	mu            sync.Mutex
	hasActive     bool
	epoch         uint64
	namespace     protocol.NamespaceBinding
	namespaceKey  string
	cancel        context.CancelFunc
	creds         protocol.CredentialInput
	client        *VerifiedHTTPClient
	uploader      *HTTPUploader
	queue         *BoundedQueue
	sealedQueues  int
	purgeOldSpool bool
	teardownErr   error
}

// TargetClientOptions specifies isolated runtime settings for NewTargetIsolatedClient.
type TargetClientOptions struct {
	Clock          protocol.Clock
	ClockEstimator *protocol.ClockEstimator
	PurgeOldSpool  bool
}

// NewTargetIsolatedClient constructs an initially unbound TargetIsolatedClient.
func NewTargetIsolatedClient(opts TargetClientOptions) *TargetIsolatedClient {
	clk := opts.Clock
	if clk == nil {
		clk = protocol.RealClock{}
	}
	return &TargetIsolatedClient{
		clock:         clk,
		estimator:     opts.ClockEstimator,
		purgeOldSpool: opts.PurgeOldSpool,
	}
}

// SwitchTarget validates the new binding and safely atomically isolates from any prior target.
func (c *TargetIsolatedClient) SwitchTarget(
	parentCtx context.Context,
	ns protocol.NamespaceBinding,
	creds protocol.CredentialInput,
	dialCfg DialPolicyConfig,
	queueCfg QueueConfig,
	useGzip bool,
	resolveTokenRef func(ctx context.Context, ref string) (protocol.SecretString, error),
) (context.Context, uint64, error) {
	if err := ns.Validate(); err != nil {
		return nil, 0, err
	}
	if err := creds.Validate(true); err != nil {
		return nil, 0, err
	}

	nsKey := ns.Key()
	queueCfg.NamespaceKey = nsKey
	if queueCfg.Clock == nil {
		queueCfg.Clock = c.clock
	}

	newClient, err := NewVerifiedHTTPClient(dialCfg)
	if err != nil {
		return nil, 0, err
	}
	newUploader, err := NewHTTPUploader(HTTPUploaderConfig{
		Client:          newClient,
		Credentials:     creds,
		ResolveTokenRef: resolveTokenRef,
		UseGzip:         useGzip,
		Clock:           c.clock,
		ClockEstimator:  c.estimator,
	})
	if err != nil {
		newClient.CloseIdleConnections()
		return nil, 0, err
	}
	newQueue, err := NewBoundedQueue(queueCfg)
	if err != nil {
		newClient.CloseIdleConnections()
		return nil, 0, err
	}

	targetCtx, targetCancel := context.WithCancel(parentCtx)

	c.mu.Lock()
	oldCancel := c.cancel
	oldQueue := c.queue
	oldClient := c.client
	oldCreds := c.creds
	oldUploader := c.uploader
	oldNsKey := c.namespaceKey
	hadActive := c.hasActive
	if c.hasActive {
		c.sealedQueues++
	}

	c.epoch++
	newEpoch := c.epoch
	c.hasActive = true
	c.namespace = ns
	c.namespaceKey = nsKey
	c.cancel = targetCancel
	c.creds = creds
	c.client = newClient
	c.uploader = newUploader
	c.queue = newQueue
	purgeSpool := c.purgeOldSpool
	c.mu.Unlock()

	// Perform teardown outside c.mu so locks never span cancellation or disk I/O.
	oldCreds.Scrub()
	oldUploader.Scrub()
	if oldCancel != nil {
		oldCancel()
	}
	if oldClient != nil {
		oldClient.CloseIdleConnections()
	}
	// A different server namespace must never inherit clock samples (T73, T77).
	if c.estimator != nil && (!hadActive || oldNsKey != nsKey) {
		c.estimator.Reset()
	}
	var teardownErr error
	if oldQueue != nil {
		oldQueue.Seal()
		if purgeSpool {
			if err := oldQueue.PurgeDiskSpool(); err != nil {
				teardownErr = fmt.Errorf("purge superseded spool: %w", protocol.RedactError(err))
			}
		}
	}
	c.mu.Lock()
	if c.epoch == newEpoch {
		c.teardownErr = teardownErr
	}
	c.mu.Unlock()

	return targetCtx, newEpoch, nil
}

// EnqueueActive appends an event strictly into the active target's queue.
func (c *TargetIsolatedClient) EnqueueActive(ev protocol.Event) (EnqueueResult, error) {
	c.mu.Lock()
	if !c.hasActive || c.queue == nil {
		c.mu.Unlock()
		return EnqueueResult{}, ErrTargetNotConfigured
	}
	queue := c.queue
	c.mu.Unlock()
	return queue.Enqueue(ev), nil
}

// FlushNextBatch peeks up to maxEvents from the active queue, uploads a versioned
// batch outside locks, and advances the queue cursor ONLY if Epoch has not switched.
func (c *TargetIsolatedClient) FlushNextBatch(ctx context.Context, node protocol.NodeSnapshot, maxEvents int) (protocol.BatchAck, error) {
	c.mu.Lock()
	if !c.hasActive || c.queue == nil || c.uploader == nil {
		c.mu.Unlock()
		return protocol.BatchAck{}, ErrTargetNotConfigured
	}
	epoch := c.epoch
	ns := c.namespace
	nsKey := c.namespaceKey
	queue := c.queue
	uploader := c.uploader
	c.mu.Unlock()

	if maxEvents <= 0 || maxEvents > protocol.MaxBatchEvents {
		maxEvents = protocol.MaxBatchEvents
	}
	events := queue.PeekBatch(maxEvents)
	if len(events) == 0 {
		return protocol.BatchAck{}, nil
	}

	maxSeq := events[len(events)-1].Sequence
	batch := protocol.TelemetryBatch{
		SchemaVersion: protocol.CurrentSchemaVersion,
		BatchID:       fmt.Sprintf("batch-e%d-s%d", epoch, maxSeq),
		IdempotencyKey: protocol.IdempotencyKey{
			AgentID:    ns.LocalNodeID,
			InstanceID: ns.InstanceID,
			SessionID:  fmt.Sprintf("epoch-%d", epoch),
			Sequence:   maxSeq,
		},
		TargetNamespaceKey: nsKey,
		BootID:             ns.InstanceID,
		Epoch:              epoch,
		Node:               node,
		Events:             events,
	}

	ack, err := uploader.SendBatch(ctx, batch)
	if err != nil {
		var uErr *UploadError
		if errors.As(err, &uErr) && uErr.Kind == FailureConflict {
			// Verify epoch before retiring conflicting events so superseded epochs cannot mutate new queue.
			c.mu.Lock()
			sameEpoch := c.hasActive && c.epoch == epoch && c.queue == queue
			c.mu.Unlock()
			if sameEpoch {
				queue.AckThrough(maxSeq)
			}
		}
		return protocol.BatchAck{}, err
	}

	c.mu.Lock()
	sameEpoch := c.hasActive && c.epoch == epoch && c.queue == queue
	c.mu.Unlock()
	if !sameEpoch {
		return ack, ErrEpochMismatch
	}

	// Never retire events that were not part of this batch, even if a faulty or
	// hostile server acknowledges a higher sequence (PROTOCOL.md §6.2).
	ackSeq := ack.AckedThroughSeq
	if ackSeq == 0 || ackSeq > maxSeq {
		ackSeq = maxSeq
	}
	queue.AckThrough(ackSeq)
	return ack, nil
}

// ActiveStats returns active epoch, namespace key, queue stats, and count of sealed queues.
func (c *TargetIsolatedClient) ActiveStats() (namespaceKey string, epoch uint64, stats QueueStats, sealedCount int) {
	c.mu.Lock()
	nsKey := c.namespaceKey
	ep := c.epoch
	q := c.queue
	sealed := c.sealedQueues
	c.mu.Unlock()

	if q != nil {
		stats = q.Stats()
	}
	return nsKey, ep, stats, sealed
}

// LastTeardownError reports a non-fatal error from tearing down the previous
// target during the most recent SwitchTarget (e.g. spool purge failure).
func (c *TargetIsolatedClient) LastTeardownError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.teardownErr
}

// Close terminates the active target cleanly.
func (c *TargetIsolatedClient) Close() error {
	c.mu.Lock()
	cancel := c.cancel
	queue := c.queue
	client := c.client
	creds := c.creds
	uploader := c.uploader
	c.hasActive = false
	c.cancel = nil
	c.queue = nil
	c.client = nil
	c.uploader = nil
	c.mu.Unlock()

	creds.Scrub()
	uploader.Scrub()
	if cancel != nil {
		cancel()
	}
	if client != nil {
		client.CloseIdleConnections()
	}
	if queue != nil {
		return queue.Close()
	}
	return nil
}
