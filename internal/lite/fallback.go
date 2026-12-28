package lite

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"runtime"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

func validFallback(host, private string, protected bool) bool {
	return (protected || runtime.GOOS == "windows" || runtime.GOOS == "linux") && protocol.ValidTunnelHost(host) && !strings.EqualFold(host, private)
}

var errGrant = errors.New("private fallback authorization unavailable")
var errBackupDelivery = errors.New("public upload unavailable, private delivery will retry")

// One delivery loop owns this state. Only a private, acknowledged batch can
// trigger authorization. A restored outbox never inherits public eligibility.
type deliveryState struct {
	previous                    *sdk.PrivateReceipt
	queue                       *protocol.QueueHealth
	sampleSeconds               int
	session, scope, host, agent string
	token                       protocol.SecretString
	controller                  *sdk.FallbackController
	eligible, expires, refresh  time.Time
	now                         func() time.Time
}
type deliveryResult struct {
	serverVersion string
	reportSeconds int
	passiveV1     bool
	relaysV1      bool
	private       bool
	err           error
	notice        string
}

func newDelivery(session string) *deliveryState {
	return &deliveryState{session: session, now: time.Now}
}

func (s *deliveryState) scrub() {
	if s.controller != nil {
		s.controller.RecordTailnetRecovered()
	}
	s.token.Clear()
	*s = deliveryState{session: s.session, now: s.now}
}

func (s *deliveryState) matches(c *ContinuousConfig) bool {
	return s.controller != nil && s.token.IsSet() && s.host == c.FallbackHost && s.agent == c.AgentID && s.scope == c.Namespace.Key()
}

func (s *deliveryState) authorized(c *ContinuousConfig, b protocol.TelemetryBatch, now time.Time) bool {
	d := b.Node.LatestDiagnostic
	return s.matches(c) && now.Before(s.expires) && s.session != "" && b.IdempotencyKey.SessionID == s.session &&
		b.IdempotencyKey.AgentID == s.agent && b.IdempotencyKey.InstanceID == c.Namespace.InstanceID && b.TargetNamespaceKey == s.scope &&
		d != nil && !d.CapturedAt.Before(s.eligible) && !d.CapturedAt.After(now)
}

func requestGrant(ctx context.Context, c *ContinuousConfig) (protocol.SecretString, error) {
	var empty protocol.SecretString
	if !c.valid() || c.FallbackHost == "" {
		return empty, errGrant
	}
	client, err := sdk.NewVerifiedHTTPClient(c.Policy)
	if err != nil || client.Channel != sdk.ChannelVerifiedTailnet {
		return empty, errGrant
	}
	defer client.CloseIdleConnections()
	field := "host"
	if ingest.EmbeddedCollector(c.AgentID) {
		field = "embedded_host"
	}
	body, err := json.Marshal(map[string]string{field: c.FallbackHost})
	if err != nil {
		return empty, errGrant
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, client.BaseURL.JoinPath("api/v1/telemetry/fallback").String(), bytes.NewReader(body))
	if err != nil {
		return empty, errGrant
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.Token.Value())
	resp, err := client.HTTPClient.Do(req)
	if err != nil {
		return empty, errGrant
	}
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 2049))
	defer clear(raw)
	if resp.Body.Close() != nil || readErr != nil || len(raw) > 2048 || resp.StatusCode != http.StatusOK || ctx.Err() != nil {
		return empty, errGrant
	}
	var grant ingest.FallbackGrant
	if json.Unmarshal(raw, &grant) != nil || grant.Host != c.FallbackHost || grant.Agent != c.AgentID ||
		grant.Namespace != c.Namespace.Key() || len(grant.Token) != 64 || grant.Token == c.Token.Value() {
		return empty, errGrant
	}
	var key [32]byte
	defer clear(key[:])
	if _, err := hex.Decode(key[:], []byte(grant.Token)); err != nil || key == [32]byte{} || strings.ToLower(grant.Token) != grant.Token {
		return empty, errGrant
	}
	canonical, err := json.Marshal(grant)
	defer clear(canonical)
	if err != nil || !bytes.Equal(bytes.TrimSpace(raw), canonical) {
		return empty, errGrant
	}
	return protocol.NewSecretString(grant.Token), nil
}

func eventAt(now time.Time, msg string) string { return now.UTC().Format(time.RFC3339) + " " + msg }

func (s *deliveryState) onPrivate(ctx context.Context, c *ContinuousConfig) deliveryResult {
	now := s.now()
	result := deliveryResult{private: true}
	if s.controller != nil {
		if s.controller.ActiveChannel() == sdk.ChannelAuthorizedPublicFallback {
			result.notice = eventAt(now, "Lite private Tailnet delivery recovered")
			s.refresh = time.Time{}
		}
		s.controller.RecordTailnetRecovered()
	}
	if c.FallbackHost == "" || now.Before(s.refresh) || ctx.Err() != nil {
		return result
	}
	// The original ACK is final even if this independent authorization fails.
	grantCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	token, err := requestGrant(grantCtx, c)
	if err != nil {
		s.scrub()
		s.refresh = now.Add(5 * time.Minute)
		if result.notice == "" {
			result.notice = eventAt(now, "Lite public fallback unavailable. Continuing over Tailnet")
		}
		return result
	}
	controller, err := sdk.NewFallbackController(sdk.FallbackPolicy{Enabled: true, AuthorizedPublicURL: "https://" + c.FallbackHost, HasBoundCredential: true})
	if err != nil {
		token.Clear()
		s.scrub()
		return result
	}
	from := s.now()
	if s.matches(c) && now.Before(s.expires) {
		from = s.eligible
	}
	s.scrub()
	s.controller, s.token = controller, token
	s.eligible, s.refresh, s.expires = from, now.Add(ingest.FallbackLifetime/2), now.Add(ingest.FallbackLifetime)
	s.agent, s.scope, s.host = c.AgentID, c.Namespace.Key(), c.FallbackHost
	return result
}

// Keep the final batch submission separate from route selection. The worker
// always supplies uploadSnapshot. The public client is built only after both
// authorization and the threshold of private connection failures.
type batchSubmitter func(context.Context, *sdk.VerifiedHTTPClient, protocol.SecretString, protocol.TelemetryBatch) (protocol.BatchAck, error)

func (s *deliveryState) deliver(ctx context.Context, c *ContinuousConfig, b protocol.TelemetryBatch, send batchSubmitter) deliveryResult {
	// A single-use hint. Do not retain it across outbox replays or attach it
	// to the independently authorized public fallback.
	period, queue, previous := s.sampleSeconds, s.queue, s.previous
	s.sampleSeconds, s.queue, s.previous = 0, nil, nil
	if s.controller != nil && (!s.matches(c) || !s.now().Before(s.expires)) {
		s.scrub()
	}
	var version string
	if s.session != "" && b.IdempotencyKey.SessionID == s.session {
		version = buildversion.Current
	} else {
		// Never attribute a previous runtime's capture to the live process.
		queue = nil
	}
	hints := reportHints{version: version, seconds: period, queue: queue, previous: previous, continuous: true}
	ack, err := reportInterval(ctx, c.Policy, c.Token, b, &hints)
	var serverVersion string
	if err == nil && version != "" && ack.QuarantinedCount == 0 {
		serverVersion = ack.ServerVersion
		// The optional fallback logic scrubs grant state even after a private
		// success. Retain only the SDK's new, target-bound receipt afterwards.
		defer func() { s.previous = hints.next }()
	}
	var seconds int
	if err == nil && b.IdempotencyKey.SessionID == s.session && !ingest.EmbeddedCollector(c.AgentID) {
		seconds = ack.ReportSeconds
	}
	if !eligibleMode(c, b) {
		s.scrub()
		return deliveryResult{err: err, private: err == nil, reportSeconds: seconds, serverVersion: serverVersion,
			relaysV1:  err == nil && version != "" && ack.RelaysV1 && ack.QuarantinedCount == 0 && ingest.FullCollector(c.AgentID),
			passiveV1: err == nil && ack.PassiveV1 && ack.QuarantinedCount == 0 && ingest.FullCollector(c.AgentID) && b.IdempotencyKey.SessionID == s.session}
	}
	if err == nil {
		result := s.onPrivate(ctx, c)
		result.reportSeconds = seconds
		result.serverVersion = serverVersion
		return result
	}
	d := s.afterFailure(ctx, c, b, err)
	if d.Channel != sdk.ChannelAuthorizedPublicFallback {
		return deliveryResult{err: err}
	}
	return s.upload(ctx, c, b, d, send)
}

func eligibleMode(c *ContinuousConfig, b protocol.TelemetryBatch) bool {
	if ingest.EmbeddedCollector(c.AgentID) {
		return b.Node.AgentMode == protocol.AgentModeEmbedded && c.EmbeddedNetwork != nil && c.FallbackHost != ""
	}
	return !ingest.FullCollector(c.AgentID) && b.Node.AgentMode == protocol.AgentModeLite && b.Node.CoreRef == ""
}

func (s *deliveryState) afterFailure(ctx context.Context, c *ContinuousConfig, b protocol.TelemetryBatch, err error) sdk.FallbackDecision {
	stay := sdk.FallbackDecision{Channel: sdk.ChannelVerifiedTailnet}
	if s.controller == nil || ctx.Err() != nil {
		return stay
	}
	now := s.now()
	// Only the pinned TCP adapter can produce this marker. Arbitrary network
	// errors (including timeouts while reading TLS or ACKs) cannot trigger it.
	if !errors.Is(err, sdk.ErrTailnetUnreachable) || errors.Is(err, sdk.ErrPeerVerificationFailed) ||
		errors.Is(err, sdk.ErrUntrustedTransport) || errors.Is(err, sdk.ErrRedirectBlocked) {
		s.scrub()
		return stay
	}
	if !s.authorized(c, b, now) {
		return stay
	}
	return s.controller.RecordTailnetFailure(sdk.FailureNetworkUnreach)
}

func (s *deliveryState) upload(ctx context.Context, c *ContinuousConfig, b protocol.TelemetryBatch, d sdk.FallbackDecision, send batchSubmitter) deliveryResult {
	var result deliveryResult
	now := s.now()
	if d.SwitchedToFallback {
		result.notice = eventAt(now, "Lite public HTTPS fallback selected after consecutive Tailnet connection failures")
	}
	limited, cancel := context.WithDeadline(ctx, s.expires)
	defer cancel()
	if !eligibleMode(c, b) || !s.authorized(c, b, now) || d.Channel != sdk.ChannelAuthorizedPublicFallback || limited.Err() != nil {
		return deliveryResult{err: errBackupDelivery}
	}
	policy := sdk.DialPolicyConfig{TransportMode: protocol.TransportModeTunnelPublicFallback,
		ServerBaseURL: "https://" + s.host, PublicFallback: s.controller, Timeout: 15 * time.Second}
	if ingest.EmbeddedCollector(c.AgentID) {
		dialer, resolve, err := c.EmbeddedNetwork(limited)
		if err != nil || dialer == nil || resolve == nil || limited.Err() != nil {
			return deliveryResult{err: errBackupDelivery, notice: eventAt(now, "Lite protected fallback unavailable. Retaining queue for private retry")}
		}
		policy.TailnetDialer, policy.ResolveHost = dialer, resolve
	} else {
		policy.TailnetDialer = &net.Dialer{Timeout: 10 * time.Second}
	}
	public, err := sdk.NewVerifiedHTTPClient(policy)
	if err == nil {
		defer public.CloseIdleConnections()
		_, err = send(limited, public, s.token, b)
	}
	if err != nil {
		// The public path cannot pause private recovery. Retain a retry delay on
		// explicit throttling, discard any body text and never change the host.
		var u *sdk.UploadError
		if errors.As(err, &u) && (u.StatusCode == 429 || u.StatusCode >= 500) {
			result.err = &sdk.UploadError{Kind: sdk.FailureServerTransient, StatusCode: u.StatusCode, RetryAfter: u.RetryAfter, Message: "public delivery delayed"}
		} else {
			result.err = errBackupDelivery
			s.scrub()
			result.notice = eventAt(now, "Lite public upload failed. Retaining queue for private retry")
		}
	}
	return result
}
