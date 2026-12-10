package g07isolation

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
)

// TransportChannel identifies the underlying network channel used to reach Server.
type TransportChannel string

const (
	ChannelVerifiedTailnet        TransportChannel = "verified_tailnet"
	ChannelAuthorizedPublicBackup TransportChannel = "authorized_public_backup"
	ChannelSystemNetwork          TransportChannel = "system_network"
)

// ListenerKind distinguishes Server's private tsnet listener from the isolated Origin listener.
type ListenerKind string

const (
	ListenerTailnetPrivate ListenerKind = "tailnet_private"
	ListenerObserverOrigin ListenerKind = "observer_origin"
)

var (
	ErrInvalidDialPolicy          = errors.New("invalid dial policy configuration")
	ErrUnverifiedTailnetChannel   = errors.New("scheme A or Tailnet endpoint requires verified_tailnet channel")
	ErrPeerNodeMismatch           = errors.New("verified peer node ID does not match bound server_node_id")
	ErrUnverifiedPeerIdentity     = errors.New("peer identity not verified by Tailnet control plane")
	ErrFakeIPRejected             = errors.New("dial target resolved or configured to FakeIP range")
	ErrNonTailnetIPRejected       = errors.New("server_tailnet_ip must be a Tailnet address")
	ErrConflictingTailnetIP       = errors.New("server_tailnet_ip conflicts with scheme A URL IP")
	ErrTLSProtocolDowngrade       = errors.New("refused protocol downgrade from https to http")
	ErrCrossOriginRedirectBlocked = errors.New("refused cross-host or cross-scheme HTTP redirect")
	ErrPublicBackupNotAuthorized  = errors.New("public backup channel is not authorized")
)

// PeerIdentity represents the control-plane verified identity of a dialed Tailnet peer.
type PeerIdentity struct {
	NodeID                 string
	TailnetIP              string
	Channel                TransportChannel
	VerifiedByControlPlane bool
}

// PeerDialer abstracts Tailnet/authorized dialers and reports verified peer identity.
type PeerDialer interface {
	DialContext(ctx context.Context, network, addr string) (net.Conn, PeerIdentity, error)
}

// DialPolicyConfig defines strict D06/T39/T54/AT23 client transport & TLS verification rules.
type DialPolicyConfig struct {
	BaseURL                       string
	ServerNodeID                  string
	ServerTailnetIP               string
	Channel                       TransportChannel
	PublicBackupEnabled           bool
	RootCAs                       *x509.CertPool
	Timeout                       time.Duration
	TransportDialer               PeerDialer
	ResolveHost                   func(ctx context.Context, host string) ([]netip.Addr, error)
	AllowLoopbackOverrideForTests bool
}

var (
	tailnetCGNATPrefix = netip.MustParsePrefix("100.64.0.0/10")
	tailnetULAPrefix   = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
	fakeIPPrefix       = netip.MustParsePrefix("198.18.0.0/15") // covers 198.18.0.0/16 benchmark/FakeIP range
)

// IsTailnetIP reports whether addr belongs to Tailscale's CGNAT IPv4 or ULA IPv6 space.
func IsTailnetIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	return tailnetCGNATPrefix.Contains(addr) || tailnetULAPrefix.Contains(addr)
}

// IsFakeIP reports whether addr belongs to the synthetic FakeIP space (198.18.0.0/15).
func IsFakeIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	return fakeIPPrefix.Contains(addr)
}

func validateTailnetOverrideIP(ipStr string, allowLoopbackForTest bool) (netip.Addr, error) {
	addr, err := netip.ParseAddr(strings.TrimSpace(ipStr))
	if err != nil {
		return netip.Addr{}, fmt.Errorf("%w: invalid server_tailnet_ip %q: %v", ErrInvalidDialPolicy, ipStr, err)
	}
	addr = addr.Unmap()
	if IsFakeIP(addr) {
		return netip.Addr{}, fmt.Errorf("%w: %s", ErrFakeIPRejected, addr)
	}
	if IsTailnetIP(addr) {
		return addr, nil
	}
	if allowLoopbackForTest && addr.IsLoopback() {
		return addr, nil
	}
	return netip.Addr{}, fmt.Errorf("%w: %s", ErrNonTailnetIPRejected, addr)
}

// NewVerifiedHTTPClient constructs an http.Client enforcing D06/T39/T54 trust boundaries:
//   - Scheme A (http://) is allowed ONLY over ChannelVerifiedTailnet with matching ServerNodeID.
//   - Scheme C / Public Backup (https://) enforces full TLS verification (never skipping verification)
//     and blocks redirects that downgrade to http:// or cross hosts.
//   - ServerTailnetIP dials <server_tailnet_ip>:<port> directly while preserving URL Host and TLS SNI.
//   - Proxy environment variables are explicitly disabled (Proxy: nil).
func NewVerifiedHTTPClient(cfg DialPolicyConfig) (*http.Client, error) {
	parsedURL, err := url.Parse(strings.TrimSpace(cfg.BaseURL))
	if err != nil {
		return nil, fmt.Errorf("%w: parse base url: %v", ErrInvalidDialPolicy, err)
	}
	if parsedURL.Scheme != "http" && parsedURL.Scheme != "https" {
		return nil, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidDialPolicy, parsedURL.Scheme)
	}
	if parsedURL.Hostname() == "" {
		return nil, fmt.Errorf("%w: empty URL hostname", ErrInvalidDialPolicy)
	}
	if parsedURL.User != nil {
		return nil, fmt.Errorf("%w: embedded URL credentials are forbidden", ErrInvalidDialPolicy)
	}
	if cfg.TransportDialer == nil {
		return nil, fmt.Errorf("%w: transport dialer is required", ErrInvalidDialPolicy)
	}

	switch cfg.Channel {
	case ChannelVerifiedTailnet:
		if strings.TrimSpace(cfg.ServerNodeID) == "" {
			return nil, fmt.Errorf("%w: server_node_id is required on verified_tailnet", ErrInvalidDialPolicy)
		}
	case ChannelAuthorizedPublicBackup:
		if parsedURL.Scheme != "https" {
			return nil, fmt.Errorf("%w: public backup requires https", ErrInvalidDialPolicy)
		}
		if !cfg.PublicBackupEnabled {
			return nil, ErrPublicBackupNotAuthorized
		}
	case ChannelSystemNetwork:
		return nil, fmt.Errorf("%w: refusing unverified system_network channel", ErrUnverifiedTailnetChannel)
	default:
		return nil, fmt.Errorf("%w: unknown channel %q", ErrInvalidDialPolicy, cfg.Channel)
	}

	if parsedURL.Scheme == "http" && cfg.Channel != ChannelVerifiedTailnet {
		return nil, ErrUnverifiedTailnetChannel
	}

	var overrideIP netip.Addr
	if strings.TrimSpace(cfg.ServerTailnetIP) != "" {
		if cfg.Channel != ChannelVerifiedTailnet {
			return nil, fmt.Errorf("%w: server_tailnet_ip is only valid on verified_tailnet", ErrInvalidDialPolicy)
		}
		overrideIP, err = validateTailnetOverrideIP(cfg.ServerTailnetIP, cfg.AllowLoopbackOverrideForTests)
		if err != nil {
			return nil, err
		}
		if parsedURL.Scheme == "http" {
			if urlIP, parseErr := netip.ParseAddr(parsedURL.Hostname()); parseErr == nil && urlIP.Unmap() != overrideIP {
				return nil, fmt.Errorf("%w: URL host %s vs %s", ErrConflictingTailnetIP, urlIP.Unmap(), overrideIP)
			}
		}
	}

	defaultPort := "80"
	if parsedURL.Scheme == "https" {
		defaultPort = "443"
	}

	var tlsCfg *tls.Config
	if parsedURL.Scheme == "https" {
		tlsCfg = &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    cfg.RootCAs,
			ServerName: parsedURL.Hostname(),
		}
	}

	transport := &http.Transport{
		Proxy:           nil, // Never inherit HTTP_PROXY / HTTPS_PROXY environment overrides.
		TLSClientConfig: tlsCfg,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, splitErr := net.SplitHostPort(addr)
			if splitErr != nil {
				host = addr
				port = defaultPort
			}

			dialAddr := net.JoinHostPort(host, port)
			if overrideIP.IsValid() {
				dialAddr = net.JoinHostPort(overrideIP.String(), port)
			} else if cfg.Channel == ChannelVerifiedTailnet {
				// Without an explicit IP override, detect FakeIP / non-Tailnet DNS answers when ResolveHost is supplied.
				if ip, parseErr := netip.ParseAddr(host); parseErr == nil {
					if IsFakeIP(ip) {
						return nil, fmt.Errorf("%w: %s", ErrFakeIPRejected, ip)
					}
				} else if cfg.ResolveHost != nil {
					addrs, resErr := cfg.ResolveHost(ctx, host)
					if resErr != nil {
						return nil, resErr
					}
					for _, a := range addrs {
						if IsFakeIP(a) {
							return nil, fmt.Errorf("%w: %s resolved to FakeIP %s", ErrFakeIPRejected, host, a)
						}
						if !IsTailnetIP(a) && !(cfg.AllowLoopbackOverrideForTests && a.IsLoopback()) {
							return nil, fmt.Errorf("%w: %s resolved to non-Tailnet address %s", ErrNonTailnetIPRejected, host, a)
						}
					}
				}
			}

			conn, peer, dialErr := cfg.TransportDialer.DialContext(ctx, network, dialAddr)
			if dialErr != nil {
				return nil, dialErr
			}

			if peer.Channel != cfg.Channel {
				_ = conn.Close()
				return nil, fmt.Errorf("%w: got channel %q, want %q", ErrUnverifiedTailnetChannel, peer.Channel, cfg.Channel)
			}
			if cfg.Channel == ChannelVerifiedTailnet {
				if !peer.VerifiedByControlPlane {
					_ = conn.Close()
					return nil, ErrUnverifiedPeerIdentity
				}
				if peer.NodeID != cfg.ServerNodeID {
					_ = conn.Close()
					return nil, fmt.Errorf("%w: got %q, want %q", ErrPeerNodeMismatch, peer.NodeID, cfg.ServerNodeID)
				}
			}
			return conn, nil
		},
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}

	pinnedTransport := &schemeAndHostPinnedRoundTripper{
		base:       transport,
		wantScheme: parsedURL.Scheme,
		wantHost:   parsedURL.Host,
	}

	client := &http.Client{
		Transport: pinnedTransport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if parsedURL.Scheme == "https" && req.URL.Scheme != "https" {
				return fmt.Errorf("%w: %s -> %s", ErrTLSProtocolDowngrade, parsedURL.Scheme, req.URL.Scheme)
			}
			if req.URL.Scheme != parsedURL.Scheme || !strings.EqualFold(req.URL.Host, parsedURL.Host) {
				return fmt.Errorf("%w: %s -> %s", ErrCrossOriginRedirectBlocked, parsedURL.Host, req.URL.Host)
			}
			if len(via) >= 5 {
				return errors.New("stopped after 5 redirects")
			}
			return nil
		},
	}

	return client, nil
}

type schemeAndHostPinnedRoundTripper struct {
	base       http.RoundTripper
	wantScheme string
	wantHost   string
}

func (p *schemeAndHostPinnedRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, fmt.Errorf("%w: nil request URL", ErrInvalidDialPolicy)
	}
	if strings.EqualFold(p.wantScheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
		return nil, fmt.Errorf("%w: direct request %s != %s", ErrTLSProtocolDowngrade, req.URL.Scheme, p.wantScheme)
	}
	if !strings.EqualFold(req.URL.Scheme, p.wantScheme) || !strings.EqualFold(req.URL.Host, p.wantHost) {
		return nil, fmt.Errorf("%w: direct request %s://%s != %s://%s", ErrCrossOriginRedirectBlocked, req.URL.Scheme, req.URL.Host, p.wantScheme, p.wantHost)
	}
	return p.base.RoundTrip(req)
}

// AgentIdentity represents an authenticated Agent identity resolved from a bound token.
type AgentIdentity struct {
	AgentID        string
	NodeID         string
	TailnetID      string
	BoundToTailnet bool
	IsBootstrap    bool
}

// PublicSession represents an isolated public Web user session.
type PublicSession struct {
	SessionID string
	Username  string
}

// OriginPolicyConfig configures the isolated Origin firewall middleware (T76, AT29).
type OriginPolicyConfig struct {
	PublicWebEnabled       bool
	PublicTelemetryEnabled bool
	AllowedOriginHosts     []string
	ValidateAgentToken     func(token string) (AgentIdentity, bool)
	ValidatePublicSession  func(r *http.Request) (PublicSession, bool)
}

type contextKey string

const (
	ctxListenerKindKey  contextKey = "g07_listener_kind"
	ctxAgentIdentityKey contextKey = "g07_agent_identity"
	ctxPublicSessionKey contextKey = "g07_public_session"
)

// ContextListenerKind extracts the ListenerKind set by boundary middleware.
func ContextListenerKind(ctx context.Context) (ListenerKind, bool) {
	v, ok := ctx.Value(ctxListenerKindKey).(ListenerKind)
	return v, ok
}

// ContextAgentIdentity extracts the verified AgentIdentity attached by Origin/Tailnet auth.
func ContextAgentIdentity(ctx context.Context) (AgentIdentity, bool) {
	v, ok := ctx.Value(ctxAgentIdentityKey).(AgentIdentity)
	return v, ok
}

var spoofedIdentityHeaders = []string{
	"X-Tailnet-Peer",
	"X-Forwarded-User",
	"X-Observer-Admin",
	"X-Tailnet-Node-Id",
	"X-Forwarded-For",
	"X-Real-Ip",
	"X-Forwarded-Host",
	"X-Forwarded-Proto",
	"Cf-Access-Authenticated-User-Email",
}

func cloneWithoutSpoofedHeaders(r *http.Request) *http.Request {
	cloned := r.Clone(r.Context())
	for _, h := range spoofedIdentityHeaders {
		cloned.Header.Del(h)
	}
	return cloned
}

func hostWithoutPort(hostport string) string {
	h := strings.TrimSpace(hostport)
	if h == "" {
		return ""
	}
	if strings.HasPrefix(h, "[") {
		if parsedHost, _, err := net.SplitHostPort(h); err == nil {
			return strings.ToLower(parsedHost)
		}
		return strings.ToLower(strings.Trim(h, "[]"))
	}
	if parsedHost, _, err := net.SplitHostPort(h); err == nil {
		return strings.ToLower(parsedHost)
	}
	return strings.ToLower(h)
}

func hostInAllowlist(hostHeader string, allowlist []string) bool {
	if len(allowlist) == 0 {
		return true
	}
	reqHost := hostWithoutPort(hostHeader)
	for _, allowed := range allowlist {
		if reqHost != "" && strings.EqualFold(reqHost, hostWithoutPort(allowed)) {
			return true
		}
	}
	return false
}

func matchesPathPrefix(cleanPath, prefix string) bool {
	return cleanPath == prefix || strings.HasPrefix(cleanPath, prefix+"/")
}

func isOriginBlockedPrivilegePath(cleanPath string) bool {
	blockedPrefixes := []string{
		"/api/v1/agents/register",
		"/api/v1/agents/policy",
		"/api/v1/diagnostics",
		"/api/v1/auth/password",
		"/api/v1/credentials",
		"/manager",
		"/api/v1/manager",
	}
	for _, p := range blockedPrefixes {
		if matchesPathPrefix(cleanPath, p) {
			return true
		}
	}
	return strings.Contains(cleanPath, "/manager/approve")
}

func isOriginPublicReadPath(cleanPath string) bool {
	if cleanPath == "/" || matchesPathPrefix(cleanPath, "/ui") {
		return true
	}
	allowedReadPrefixes := []string{
		"/api/v1/nodes",
		"/api/v1/links",
		"/api/v1/topology",
		"/api/v1/events",
		"/api/v1/derp/regions",
		"/api/v1/derp/analysis",
		"/api/v1/derp/jobs",
		"/api/v1/stream",
	}
	for _, p := range allowedReadPrefixes {
		if matchesPathPrefix(cleanPath, p) {
			return true
		}
	}
	return false
}

func extractBearerToken(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) < 7 || !strings.EqualFold(auth[:7], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(auth[7:])
}

func containsRawPathTraversal(rawPaths ...string) bool {
	for _, p := range rawPaths {
		if p == "" {
			continue
		}
		lower := strings.ToLower(p)
		if strings.Contains(lower, `\`) || strings.Contains(lower, "%2e%2e") || strings.Contains(lower, "%5c") {
			return true
		}
		for _, seg := range strings.Split(p, "/") {
			if seg == ".." {
				return true
			}
		}
	}
	return false
}

// NewOriginFirewallHandler enforces T76/AT29 isolation on ListenerObserverOrigin.
func NewOriginFirewallHandler(cfg OriginPolicyConfig, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = cloneWithoutSpoofedHeaders(r)
		ctx := context.WithValue(r.Context(), ctxListenerKindKey, ListenerObserverOrigin)
		r = r.WithContext(ctx)

		if !hostInAllowlist(r.Host, cfg.AllowedOriginHosts) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if !cfg.PublicWebEnabled && !cfg.PublicTelemetryEnabled {
			http.Error(w, "origin disabled", http.StatusForbidden)
			return
		}

		if containsRawPathTraversal(r.URL.Path, r.URL.RawPath, r.RequestURI) {
			http.Error(w, "path traversal blocked on observer-origin", http.StatusForbidden)
			return
		}

		cleanPath := path.Clean("/" + r.URL.Path)
		r.URL.Path = cleanPath
		r.URL.RawPath = ""

		if isOriginBlockedPrivilegePath(cleanPath) {
			http.Error(w, "route blocked on observer-origin", http.StatusForbidden)
			return
		}

		if cleanPath == "/api/v1/telemetry/batch" {
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			if !cfg.PublicTelemetryEnabled {
				http.Error(w, "public telemetry disabled", http.StatusForbidden)
				return
			}
			token := extractBearerToken(r)
			if token == "" {
				http.Error(w, "missing bound agent token", http.StatusUnauthorized)
				return
			}
			if cfg.ValidateAgentToken == nil {
				http.Error(w, "token validator unavailable", http.StatusForbidden)
				return
			}
			ident, ok := cfg.ValidateAgentToken(token)
			if !ok {
				http.Error(w, "invalid agent token", http.StatusUnauthorized)
				return
			}
			if ident.IsBootstrap || !ident.BoundToTailnet {
				http.Error(w, "bootstrap or unbound token rejected on origin", http.StatusForbidden)
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), ctxAgentIdentityKey, ident))
			next.ServeHTTP(w, r)
			return
		}

		if isOriginPublicReadPath(cleanPath) {
			if !cfg.PublicWebEnabled {
				http.Error(w, "public web disabled", http.StatusForbidden)
				return
			}
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				http.Error(w, "mutating methods blocked on public web", http.StatusForbidden)
				return
			}
			if cfg.ValidatePublicSession == nil {
				http.Error(w, "public session validator unavailable", http.StatusUnauthorized)
				return
			}
			sess, ok := cfg.ValidatePublicSession(r)
			if !ok {
				http.Error(w, "public web authentication required", http.StatusUnauthorized)
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), ctxPublicSessionKey, sess))
			next.ServeHTTP(w, r)
			return
		}

		http.Error(w, "route not allowed on observer-origin", http.StatusForbidden)
	})
}

// NewTailnetPrivateHandler wraps Server's private tsnet listener, stripping untrusted proxy headers
// and blocking Manager approval endpoints from ever running inside Server.
func NewTailnetPrivateHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = cloneWithoutSpoofedHeaders(r)
		ctx := context.WithValue(r.Context(), ctxListenerKindKey, ListenerTailnetPrivate)
		r = r.WithContext(ctx)

		cleanPath := path.Clean("/" + r.URL.Path)
		if matchesPathPrefix(cleanPath, "/manager") || matchesPathPrefix(cleanPath, "/api/v1/manager") || strings.Contains(cleanPath, "/manager/approve") {
			http.Error(w, "manager approval routes are isolated from server listener", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// SessionScope isolates cookies across Scheme A, Scheme C, Public Web, and Manager Approval.
type SessionScope string

const (
	ScopeServerSchemeA   SessionScope = "server_scheme_a"
	ScopeServerSchemeC   SessionScope = "server_scheme_c"
	ScopeServerPublicWeb SessionScope = "server_public_web"
	ScopeManagerApproval SessionScope = "manager_approval"
)

// SessionRecord stores a scoped authenticated session and its CSRF token.
type SessionRecord struct {
	ID        string
	Scope     SessionScope
	Username  string
	CSRFToken string
	IssuedAt  time.Time
	ExpiresAt time.Time
}

var (
	ErrSessionMissing       = errors.New("session cookie missing")
	ErrSessionInvalid       = errors.New("session invalid or expired")
	ErrSessionCrossScope    = errors.New("cross-scope session cookie rejected")
	ErrHostNotAllowed       = errors.New("request Host header not in allowlist")
	ErrCSRFValidationFailed = errors.New("CSRF token or Origin validation failed")
	ErrTLSRequired          = errors.New("TLS transport is required for this endpoint")
)

func cookieNameForScope(scope SessionScope) string {
	switch scope {
	case ScopeServerSchemeA:
		return "obs_a_session"
	case ScopeServerSchemeC:
		return "__Host-obs_c_session"
	case ScopeServerPublicWeb:
		return "__Host-obs_pub_session"
	case ScopeManagerApproval:
		return "__Host-obs_mgr_session"
	default:
		return ""
	}
}

func randomToken(byteLen int) (string, error) {
	buf := make([]byte, byteLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// SessionGuard enforces ARCHITECTURE.md §6.2 & AT34 cookie, CSRF, Host, and TLS isolation.
type SessionGuard struct {
	mu       sync.RWMutex
	clock    Clock
	sessions map[string]SessionRecord
}

// NewSessionGuard creates a SessionGuard using the provided Clock.
func NewSessionGuard(clk Clock) *SessionGuard {
	if clk == nil {
		clk = RealClock{}
	}
	return &SessionGuard{
		clock:    clk,
		sessions: make(map[string]SessionRecord),
	}
}

// IssueCookie creates a scope-isolated session and its HTTP cookie attributes.
func (g *SessionGuard) IssueCookie(scope SessionScope, username string, ttl time.Duration) (*http.Cookie, SessionRecord, error) {
	cookieName := cookieNameForScope(scope)
	if cookieName == "" {
		return nil, SessionRecord{}, fmt.Errorf("unsupported session scope %q", scope)
	}
	id, err := randomToken(32)
	if err != nil {
		return nil, SessionRecord{}, err
	}
	csrf, err := randomToken(24)
	if err != nil {
		return nil, SessionRecord{}, err
	}
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	now := g.clock.Now()
	rec := SessionRecord{
		ID:        id,
		Scope:     scope,
		Username:  username,
		CSRFToken: csrf,
		IssuedAt:  now,
		ExpiresAt: now.Add(ttl),
	}

	g.mu.Lock()
	g.sessions[id] = rec
	g.mu.Unlock()

	secure := scope != ScopeServerSchemeA
	sameSite := http.SameSiteLaxMode
	if scope == ScopeManagerApproval {
		sameSite = http.SameSiteStrictMode
	}

	cookie := &http.Cookie{
		Name:     cookieName,
		Value:    id,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: sameSite,
		MaxAge:   int(ttl.Seconds()),
		Expires:  rec.ExpiresAt,
	}
	return cookie, rec, nil
}

// ValidateRequest enforces Host allowlist, TLS rules, scope cookie isolation, and CSRF checks.
func (g *SessionGuard) ValidateRequest(scope SessionScope, allowedHosts []string, r *http.Request) (SessionRecord, error) {
	if !hostInAllowlist(r.Host, allowedHosts) {
		return SessionRecord{}, ErrHostNotAllowed
	}
	if (scope == ScopeManagerApproval || scope == ScopeServerSchemeC) && r.TLS == nil {
		return SessionRecord{}, ErrTLSRequired
	}

	targetCookieName := cookieNameForScope(scope)
	if targetCookieName == "" {
		return SessionRecord{}, ErrSessionInvalid
	}

	// Reject any request attempting to reuse a session cookie belonging to a different scope.
	for _, otherScope := range []SessionScope{ScopeServerSchemeA, ScopeServerSchemeC, ScopeServerPublicWeb, ScopeManagerApproval} {
		if otherScope == scope {
			continue
		}
		if _, err := r.Cookie(cookieNameForScope(otherScope)); err == nil {
			return SessionRecord{}, fmt.Errorf("%w: unexpected %s cookie", ErrSessionCrossScope, otherScope)
		}
	}

	c, err := r.Cookie(targetCookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return SessionRecord{}, ErrSessionMissing
	}

	g.mu.RLock()
	rec, ok := g.sessions[c.Value]
	g.mu.RUnlock()
	if !ok {
		return SessionRecord{}, ErrSessionInvalid
	}
	if rec.Scope != scope {
		return SessionRecord{}, ErrSessionCrossScope
	}
	if g.clock.Now().After(rec.ExpiresAt) {
		return SessionRecord{}, ErrSessionInvalid
	}

	if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch || r.Method == http.MethodDelete {
		gotCSRF := r.Header.Get("X-CSRF-Token")
		if len(gotCSRF) == 0 || subtle.ConstantTimeCompare([]byte(gotCSRF), []byte(rec.CSRFToken)) != 1 {
			return SessionRecord{}, ErrCSRFValidationFailed
		}
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
			originURL, parseErr := url.Parse(origin)
			if parseErr != nil {
				return SessionRecord{}, ErrCSRFValidationFailed
			}
			expectedScheme := "https"
			if scope == ScopeServerSchemeA {
				expectedScheme = "http"
			}
			if originURL.Scheme != expectedScheme || !hostInAllowlist(originURL.Host, allowedHosts) {
				return SessionRecord{}, ErrCSRFValidationFailed
			}
		}
	}

	return rec, nil
}

// NewManagerApprovalHandler enforces Manager-only TLS, isolated Manager session, and frame-busting headers (AT34).
func NewManagerApprovalHandler(guard *SessionGuard, allowedHosts []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		w.Header().Set("Cache-Control", "no-store")

		if r.TLS == nil {
			http.Error(w, "manager web approval requires TLS", http.StatusForbidden)
			return
		}
		rec, err := guard.ValidateRequest(ScopeManagerApproval, allowedHosts, r)
		if err != nil {
			status := http.StatusForbidden
			if errors.Is(err, ErrSessionMissing) {
				status = http.StatusUnauthorized
			}
			http.Error(w, err.Error(), status)
			return
		}
		_ = rec
		next.ServeHTTP(w, r)
	})
}
