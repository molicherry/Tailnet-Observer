package sdk

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

var (
	// ErrTailnetUnreachable may be returned only by a verified, pinned TCP
	// dial that could not connect. Identity, TLS and HTTP errors are distinct.
	ErrTailnetUnreachable = errors.New("verified Tailnet TCP destination unreachable")
	// ErrInvalidDialPolicy indicates invalid Scheme A/C or Tailnet dial configuration.
	ErrInvalidDialPolicy = errors.New("invalid SDK transport/dial policy")
	// ErrUntrustedTransport indicates plaintext HTTP on unverified non-Tailnet path or Scheme C downgrade.
	ErrUntrustedTransport = errors.New("untrusted telemetry transport: plaintext HTTP rejected")
	// ErrRedirectBlocked indicates an HTTP redirect was blocked to prevent downgrade or token leakage.
	ErrRedirectBlocked = errors.New("redirect blocked on verified telemetry transport")
	// ErrPeerVerificationFailed indicates Tailnet channel peer/node ID verification failed.
	ErrPeerVerificationFailed = errors.New("tailnet peer identity verification failed")
)

// TransportChannel identifies the physical channel used for telemetry transport.
type TransportChannel string

const (
	ChannelVerifiedTailnet          TransportChannel = "verified_tailnet"
	ChannelAuthorizedPublicFallback TransportChannel = "authorized_public_fallback"
)

// Dialer freezes docs/ARCHITECTURE.md §5's dedicated SDK dialer contract.
type Dialer interface {
	DialContext(ctx context.Context, network, addr string) (net.Conn, error)
}

// TailnetPeerVerifier checks that a Tailnet direct connection reaches ExpectedServerNodeID.
type TailnetPeerVerifier func(ctx context.Context, dialIP netip.Addr, expectedServerNodeID string) error

// HostResolver resolves hostnames without leaking telemetry lookups into global proxy rules.
type HostResolver func(ctx context.Context, host string) ([]netip.Addr, error)

// DialPolicyConfig governs Scheme A (verified Tailnet HTTP) and Scheme C
// (HTTPS with optional explicit ServerTailnetIP direct dial preserving Host & SNI).
type DialPolicyConfig struct {
	TransportMode        protocol.TransportMode
	ServerBaseURL        string
	ServerTailnetIP      string
	ExpectedServerNodeID string
	AllowTailnetHTTP     bool
	TailnetDialer        Dialer
	VerifyTailnetPeer    TailnetPeerVerifier
	ResolveHost          HostResolver
	RootCAs              *x509.CertPool
	Timeout              time.Duration
	// PublicFallback is required only for the explicitly authorized HTTPS channel.
	PublicFallback *FallbackController
}

// VerifiedHTTPClient wraps a hardened *http.Client whose transport strictly prevents
// scheme downgrades, host mismatches, FakeIP destinations, and InsecureSkipVerify.
type VerifiedHTTPClient struct {
	HTTPClient    *http.Client
	BaseURL       *url.URL
	TransportMode protocol.TransportMode
	Channel       TransportChannel
	DirectDialIP  *netip.Addr
	transport     *http.Transport
}

// CloseIdleConnections drains pooled keep-alive sockets (called on target switch).
func (c *VerifiedHTTPClient) CloseIdleConnections() {
	if c != nil && c.transport != nil {
		c.transport.CloseIdleConnections()
	}
}

// NewVerifiedHTTPClient constructs an *http.Client enforcing PRD D06, T54, §8.1.2:
//   - Scheme A: plaintext HTTP strictly confined to verified Tailnet IPs
//   - Scheme C: HTTPS verified via public/configured CAs; when ServerTailnetIP is
//     specified, dials that IP directly over TailnetDialer while preserving original
//     URL hostname for HTTP Host, TLS ServerName (SNI), and X.509 verification.
//   - Validates certificates and blocks all HTTP redirects.
func NewVerifiedHTTPClient(cfg DialPolicyConfig) (*VerifiedHTTPClient, error) {
	rawURL := strings.TrimSpace(cfg.ServerBaseURL)
	if rawURL == "" {
		return nil, fmt.Errorf("%w: server_base_url is required", ErrInvalidDialPolicy)
	}
	parsedURL, err := url.Parse(rawURL)
	if err != nil || parsedURL.Host == "" {
		return nil, fmt.Errorf("%w: invalid server_base_url %q", ErrInvalidDialPolicy, protocol.RedactSecrets(rawURL))
	}
	expectedHost := parsedURL.Hostname()
	expectedScheme := strings.ToLower(parsedURL.Scheme)
	if expectedScheme != "https" && expectedScheme != "http" {
		return nil, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidDialPolicy, parsedURL.Scheme)
	}

	if ip, err := netip.ParseAddr(expectedHost); err == nil {
		if protocol.IsFakeIP(ip) {
			return nil, fmt.Errorf("%w: host uses forbidden FakeIP %s", protocol.ErrFakeIPForbidden, ip.Unmap())
		}
	}

	var overrideIP netip.Addr
	if rawOverride := strings.TrimSpace(cfg.ServerTailnetIP); rawOverride != "" {
		overrideIP, err = protocol.ValidateServerTailnetIP(rawOverride)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidDialPolicy, err)
		}
	}

	channel := ChannelVerifiedTailnet
	if cfg.TransportMode == protocol.TransportModeTunnelPublicFallback {
		channel = ChannelAuthorizedPublicFallback
		if cfg.PublicFallback == nil || !cfg.PublicFallback.permits(cfg.ServerBaseURL) ||
			cfg.ServerTailnetIP != "" || cfg.ExpectedServerNodeID != "" || cfg.AllowTailnetHTTP ||
			cfg.VerifyTailnetPeer != nil || cfg.RootCAs != nil || cfg.TailnetDialer == nil {
			return nil, fmt.Errorf("%w: missing or mismatched public channel authorization", ErrUntrustedTransport)
		}
	} else if cfg.PublicFallback != nil {
		return nil, ErrInvalidDialPolicy
	}

	switch expectedScheme {
	case "http":
		// Public fallback MUST NEVER use plaintext HTTP (PRD D06, T54).
		if channel == ChannelAuthorizedPublicFallback {
			return nil, fmt.Errorf("%w: public fallback cannot use plaintext http", ErrUntrustedTransport)
		}
		if !cfg.AllowTailnetHTTP {
			return nil, fmt.Errorf("%w: plaintext http requires AllowTailnetHTTP=true over verified Tailnet", ErrUntrustedTransport)
		}
		if hostIP, err := netip.ParseAddr(expectedHost); err == nil {
			if !protocol.IsTailnetIP(hostIP) {
				return nil, fmt.Errorf("%w: http host %s is not a Tailnet IP", ErrUntrustedTransport, hostIP)
			}
			overrideIP = hostIP.Unmap()
		} else if !overrideIP.IsValid() {
			return nil, fmt.Errorf("%w: plaintext http with hostname %q requires explicit valid server_tailnet_ip", ErrUntrustedTransport, expectedHost)
		}
	case "https":
		if cfg.TransportMode == protocol.TransportModeSchemeATailnetHTTP {
			return nil, fmt.Errorf("%w: scheme_a_tailnet_http mismatches https URL", ErrInvalidDialPolicy)
		}
	}

	// Verified Tailnet traffic must reuse the outbound's own tsnet Dialer (or the
	// bound server_tailnet_ip dialer); it never falls back to the system network
	// stack or a proxy group (AGENTS.md §3.2, PRD 8.1.1).
	if cfg.TailnetDialer == nil && channel == ChannelVerifiedTailnet {
		return nil, fmt.Errorf("%w: tailnet dialer is required for verified Tailnet connections", ErrInvalidDialPolicy)
	}
	if strings.TrimSpace(cfg.ExpectedServerNodeID) != "" && cfg.VerifyTailnetPeer == nil {
		return nil, fmt.Errorf("%w: expected_server_node_id requires a VerifyTailnetPeer callback", ErrInvalidDialPolicy)
	}

	resolver := cfg.ResolveHost
	if resolver == nil {
		resolver = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}

	baseDial := cfg.TailnetDialer
	if baseDial == nil {
		baseDial = &net.Dialer{Timeout: 15 * time.Second}
	}

	resolveDialTarget := func(ctx context.Context, host, port string) (netip.Addr, string, error) {
		if overrideIP.IsValid() {
			if cfg.VerifyTailnetPeer != nil {
				if err := cfg.VerifyTailnetPeer(ctx, overrideIP, cfg.ExpectedServerNodeID); err != nil {
					// A verified pinned TCP challenge may identify an unreachable
					// network. Never promote wrapped or mixed verification errors.
					if err == ErrTailnetUnreachable && ctx.Err() == nil {
						return netip.Addr{}, "", err
					}
					return netip.Addr{}, "", fmt.Errorf("%w: %w", ErrPeerVerificationFailed, err)
				}
			}
			return overrideIP, net.JoinHostPort(overrideIP.String(), port), nil
		}

		if literalIP, err := netip.ParseAddr(host); err == nil {
			if protocol.IsFakeIP(literalIP) {
				return netip.Addr{}, "", fmt.Errorf("%w: resolved literal IP %s", protocol.ErrFakeIPForbidden, literalIP.Unmap())
			}
			if channel == ChannelVerifiedTailnet {
				if !protocol.IsTailnetIP(literalIP) {
					return netip.Addr{}, "", fmt.Errorf("%w: literal IP %s is not a Tailnet address", ErrUntrustedTransport, literalIP)
				}
				if cfg.VerifyTailnetPeer != nil {
					if err := cfg.VerifyTailnetPeer(ctx, literalIP.Unmap(), cfg.ExpectedServerNodeID); err != nil {
						return netip.Addr{}, "", fmt.Errorf("%w: %w", ErrPeerVerificationFailed, err)
					}
				}
			}
			return literalIP.Unmap(), net.JoinHostPort(literalIP.Unmap().String(), port), nil
		}

		ips, err := resolver(ctx, host)
		if err != nil {
			return netip.Addr{}, "", fmt.Errorf("resolve %q: %w", host, err)
		}
		if len(ips) == 0 {
			return netip.Addr{}, "", fmt.Errorf("resolve %q: no addresses returned", host)
		}
		for _, candidate := range ips {
			unmapped := candidate.Unmap()
			if protocol.IsFakeIP(unmapped) {
				return netip.Addr{}, "", fmt.Errorf("%w: DNS resolved %q to FakeIP %s", protocol.ErrFakeIPForbidden, host, unmapped)
			}
			if channel == ChannelAuthorizedPublicFallback && !ValidPublicDestination(unmapped) {
				return netip.Addr{}, "", ErrUntrustedTransport
			}
		}
		chosen := ips[0].Unmap()
		if channel == ChannelVerifiedTailnet {
			foundTailnet := false
			for _, candidate := range ips {
				unmapped := candidate.Unmap()
				if protocol.IsTailnetIP(unmapped) {
					chosen = unmapped
					foundTailnet = true
					break
				}
			}
			if !foundTailnet {
				return netip.Addr{}, "", fmt.Errorf("%w: %q resolved to non-Tailnet address %s", ErrUntrustedTransport, host, chosen)
			}
			if cfg.VerifyTailnetPeer != nil {
				if err := cfg.VerifyTailnetPeer(ctx, chosen, cfg.ExpectedServerNodeID); err != nil {
					return netip.Addr{}, "", fmt.Errorf("%w: %w", ErrPeerVerificationFailed, err)
				}
			}
		}
		return chosen, net.JoinHostPort(chosen.String(), port), nil
	}

	dialPlain := func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid dial address %q: %w", addr, err)
		}
		if !strings.EqualFold(host, expectedHost) {
			return nil, fmt.Errorf("%w: dial host %q drifted from configured %q", ErrUntrustedTransport, host, expectedHost)
		}
		_, targetAddr, err := resolveDialTarget(ctx, host, port)
		if err != nil {
			return nil, err
		}
		return baseDial.DialContext(ctx, network, targetAddr)
	}

	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    cfg.RootCAs,
		ServerName: expectedHost,
	}

	dialTLS := func(ctx context.Context, network, addr string) (net.Conn, error) {
		rawConn, err := dialPlain(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		connTLS := tls.Client(rawConn, tlsCfg.Clone())
		if err := connTLS.HandshakeContext(ctx); err != nil {
			hsErr := fmt.Errorf("tls handshake: %w", err)
			if cErr := rawConn.Close(); cErr != nil {
				return nil, errors.Join(hsErr, fmt.Errorf("close raw conn: %w", cErr))
			}
			return nil, hsErr
		}
		return connTLS, nil
	}

	tr := &http.Transport{
		DialContext:       dialPlain,
		DialTLSContext:    dialTLS,
		ForceAttemptHTTP2: true,
		MaxIdleConns:      4,
		IdleConnTimeout:   30 * time.Second,
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}

	pinnedRT := &schemeAndHostPinnedRoundTripper{
		fallback:       cfg.PublicFallback,
		expectedScheme: expectedScheme,
		expectedHost:   expectedHost,
		expectedPort:   defaultPortForURL(parsedURL),
		next:           tr,
	}

	client := &http.Client{
		Timeout:   timeout,
		Transport: pinnedRT,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return fmt.Errorf("%w: blocked redirect to %q", ErrRedirectBlocked, protocol.RedactSecrets(req.URL.String()))
		},
	}

	var ptrOverride *netip.Addr
	if overrideIP.IsValid() {
		cp := overrideIP
		ptrOverride = &cp
	}

	return &VerifiedHTTPClient{
		HTTPClient:    client,
		BaseURL:       parsedURL,
		TransportMode: cfg.TransportMode,
		Channel:       channel,
		DirectDialIP:  ptrOverride,
		transport:     tr,
	}, nil
}

func defaultPortForURL(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return "80"
}

type schemeAndHostPinnedRoundTripper struct {
	fallback       *FallbackController
	expectedScheme string
	expectedHost   string
	expectedPort   string
	next           http.RoundTripper
}

func (r *schemeAndHostPinnedRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, fmt.Errorf("%w: nil request URL", ErrInvalidDialPolicy)
	}
	reqScheme := strings.ToLower(req.URL.Scheme)
	if r.fallback != nil && (!r.fallback.permits("https://"+req.URL.Host) ||
		req.Method != http.MethodPost || req.URL.Path != defaultBatchPath || req.URL.RawPath != "" ||
		req.URL.RawQuery != "" || req.URL.ForceQuery || req.URL.Fragment != "" || req.URL.User != nil ||
		req.URL.Opaque != "" || req.Host != req.URL.Host) {
		return nil, ErrUntrustedTransport
	}
	if reqScheme != r.expectedScheme {
		return nil, fmt.Errorf("%w: request scheme %q drifted from %q (anti-downgrade guard)", ErrUntrustedTransport, reqScheme, r.expectedScheme)
	}
	reqHost := req.URL.Hostname()
	if !strings.EqualFold(reqHost, r.expectedHost) {
		return nil, fmt.Errorf("%w: request host %q drifted from pinned %q", ErrUntrustedTransport, reqHost, r.expectedHost)
	}
	reqPort := defaultPortForURL(req.URL)
	if reqPort != r.expectedPort {
		if _, err := strconv.Atoi(reqPort); err != nil || reqPort != r.expectedPort {
			return nil, fmt.Errorf("%w: request port %q drifted from pinned %q", ErrUntrustedTransport, reqPort, r.expectedPort)
		}
	}
	return r.next.RoundTrip(req)
}

// FailureKind categorizes upload failures for AT13 fallback & backoff decisions.
type FailureKind string

const (
	FailureNone            FailureKind = "none"
	FailureNetworkUnreach  FailureKind = "network_unreachable"
	FailureServerTransient FailureKind = "server_transient"
	FailureAuthRejected    FailureKind = "auth_rejected"
	FailureConflict        FailureKind = "idempotency_conflict"
)

// FallbackPolicy defines explicit authorization bounds for AT13 public fallback.
type FallbackPolicy struct {
	Enabled                       bool
	AuthorizedPublicURL           string
	HasBoundCredential            bool
	MaxConsecutiveTailnetFailures int
	Clock                         protocol.Clock
}

// FallbackDecision reports the outcome after recording a Tailnet failure.
type FallbackDecision struct {
	Channel            TransportChannel
	SwitchedToFallback bool
	Reason             string
}

// FallbackController governs switching between ChannelVerifiedTailnet and
// ChannelAuthorizedPublicFallback per PRD §8.1.1 & AT13:
//   - Only consecutive, explicit network unreachable errors can trigger fallback.
//   - Plaintext HTTP or unconfigured public URL NEVER triggers fallback.
//   - Recovers back to ChannelVerifiedTailnet immediately when Tailnet succeeds.
type FallbackController struct {
	mu                  sync.Mutex
	policy              FallbackPolicy
	activeChannel       TransportChannel
	consecutiveFailures int
}

// NewFallbackController constructs a FallbackController starting on ChannelVerifiedTailnet.
func NewFallbackController(policy FallbackPolicy) (*FallbackController, error) {
	if policy.Enabled {
		raw := strings.TrimSpace(policy.AuthorizedPublicURL)
		u, err := url.Parse(raw)
		if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
			return nil, fmt.Errorf("%w: authorized fallback URL must be valid https://", ErrUntrustedTransport)
		}
		if ip, err := netip.ParseAddr(u.Hostname()); err == nil && protocol.IsFakeIP(ip) {
			return nil, fmt.Errorf("%w: fallback URL uses forbidden FakeIP", protocol.ErrFakeIPForbidden)
		}
		if !protocol.ValidTunnelHost(u.Hostname()) || policy.AuthorizedPublicURL != "https://"+u.Hostname() {
			return nil, ErrUntrustedTransport
		}
		if !policy.HasBoundCredential {
			return nil, fmt.Errorf("%w: authorized public fallback requires bound credential", ErrInvalidDialPolicy)
		}
	}
	if policy.MaxConsecutiveTailnetFailures == 0 {
		policy.MaxConsecutiveTailnetFailures = 3
	} else if policy.MaxConsecutiveTailnetFailures < 2 || policy.MaxConsecutiveTailnetFailures > 10 {
		return nil, ErrInvalidDialPolicy
	}
	if policy.Clock == nil {
		policy.Clock = protocol.RealClock{}
	}
	return &FallbackController{
		policy:        policy,
		activeChannel: ChannelVerifiedTailnet,
	}, nil
}

// ActiveChannel returns the currently active telemetry transport channel.
func (f *FallbackController) ActiveChannel() TransportChannel {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.activeChannel
}

// RecordTailnetFailure records a failure and determines whether authorized public
// fallback is permitted (strictly respecting AT13 401/403 exclusion).
func (f *FallbackController) RecordTailnetFailure(kind FailureKind) FallbackDecision {
	f.mu.Lock()
	defer f.mu.Unlock()

	if kind != FailureNetworkUnreach {
		f.activeChannel = ChannelVerifiedTailnet
		f.consecutiveFailures = 0
		return FallbackDecision{
			Channel:            f.activeChannel,
			SwitchedToFallback: false,
			Reason:             "network_unreachable_not_confirmed",
		}
	}

	f.consecutiveFailures = min(f.consecutiveFailures+1, f.policy.MaxConsecutiveTailnetFailures)
	if !f.policy.Enabled {
		return FallbackDecision{
			Channel:            f.activeChannel,
			SwitchedToFallback: false,
			Reason:             "public_fallback_disabled",
		}
	}

	if f.activeChannel == ChannelAuthorizedPublicFallback {
		return FallbackDecision{Channel: f.activeChannel, Reason: "tailnet_still_unreachable"}
	}
	if f.consecutiveFailures >= f.policy.MaxConsecutiveTailnetFailures {
		f.activeChannel = ChannelAuthorizedPublicFallback
		return FallbackDecision{
			Channel:            f.activeChannel,
			SwitchedToFallback: true,
			Reason:             "tailnet_failure_threshold_reached",
		}
	}

	return FallbackDecision{
		Channel:            f.activeChannel,
		SwitchedToFallback: false,
		Reason:             "awaiting_threshold",
	}
}

// RecordTailnetRecovered switches immediately back to ChannelVerifiedTailnet (AT13).
func (f *FallbackController) RecordTailnetRecovered() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.consecutiveFailures = 0
	f.activeChannel = ChannelVerifiedTailnet
}
