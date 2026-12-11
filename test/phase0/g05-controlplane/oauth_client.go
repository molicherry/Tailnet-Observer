package g05controlplane

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tailscale/hujson"
)

const (
	// DefaultTailscaleAPIBaseURL is the default control plane API endpoint for Tailscale v2.
	DefaultTailscaleAPIBaseURL = "https://api.tailscale.com"
	// DefaultTailscaleOAuthTokenURL is the official OAuth2 client credentials token endpoint.
	DefaultTailscaleOAuthTokenURL = "https://api.tailscale.com/api/v2/oauth/token"

	maxPolicyBodyBytes = 10 << 20 // 10 MiB, matching tailscale client/tailscale limit
	maxOAuthBodyBytes  = 1 << 20  // 1 MiB
)

var (
	// ErrMissingETag is returned before issuing any HTTP request when If-Match ETag is empty.
	ErrMissingETag = errors.New("missing ETag: unconditional policy overwrite is prohibited (PRD T49)")
	// ErrPolicyConflict is returned on HTTP 412 Precondition Failed; callers must re-read, re-plan, and re-approve.
	ErrPolicyConflict = errors.New("policy version conflict (HTTP 412 Precondition Failed): aborting without retry")
	// ErrInvalidOAuthScope is returned when OAuth scopes are empty, incomplete, or overbroad.
	ErrInvalidOAuthScope = errors.New("invalid OAuth scope configuration")
	// ErrInsecureTransport is returned when plain HTTP is requested for a non-loopback endpoint.
	ErrInsecureTransport = errors.New("plain HTTP is prohibited for non-loopback control plane endpoints")
	// ErrNotImplemented indicates a P1-reserved control plane capability (e.g. Headscale).
	ErrNotImplemented = errors.New("control plane provider capability reserved for P1")
	// ErrRedirectBlocked indicates an HTTP redirect was blocked to protect credentials.
	ErrRedirectBlocked = errors.New("cross-request redirect blocked for control plane credentials")

	// RequiredOAuthScopes defines the minimum least-privilege Tailscale OAuth scope set
	// verified for DERP policy automation (PRD 9.5, 9.7).
	RequiredOAuthScopes = []string{
		"policy_file",
		"devices:core:read",
		"devices:posture_attributes",
	}

	tskeyPattern  = regexp.MustCompile(`tskey-[A-Za-z0-9_-]+`)
	bearerPattern = regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9._~+/=-]+`)
)

// ControlPlaneNode is a vendor-neutral representation of a control plane device.
type ControlPlaneNode struct {
	ID                string   `json:"id"`
	NodeID            string   `json:"nodeId"`
	Name              string   `json:"name"`
	HostName          string   `json:"hostname"`
	Addresses         []string `json:"addresses"`
	Tags              []string `json:"tags,omitempty"`
	Online            bool     `json:"online,omitempty"`
	KeyExpiryDisabled bool     `json:"keyExpiryDisabled,omitempty"`
}

// DERPMapSnapshot is a vendor-neutral snapshot of custom DERP regions on the control plane.
type DERPMapSnapshot struct {
	OmitDefaultRegions bool                      `json:"omitDefaultRegions"`
	Regions            map[int]ManagedDERPRegion `json:"regions"`
}

// ControlPlaneReadProvider defines read-only control plane queries (aligned with docs/ARCHITECTURE.md §5).
type ControlPlaneReadProvider interface {
	Type() string
	DiscoverNodes(ctx context.Context) ([]ControlPlaneNode, error)
	CurrentDERPMap(ctx context.Context) (DERPMapSnapshot, error)
}

// ControlPlaneWriteProvider defines conditional policy read/write operations reserved for Manager
// (aligned with docs/ARCHITECTURE.md §5).
type ControlPlaneWriteProvider interface {
	ControlPlaneReadProvider
	GetPolicyWithETag(ctx context.Context) (rawPolicy []byte, etag string, err error)
	PutPolicyIfMatch(ctx context.Context, rawPolicy []byte, etag string) (newETag string, err error)
}

var (
	_ ControlPlaneReadProvider  = (*TailscalePolicyClient)(nil)
	_ ControlPlaneWriteProvider = (*TailscalePolicyClient)(nil)
	_ ControlPlaneReadProvider  = (*HeadscaleStubProvider)(nil)
	_ ControlPlaneWriteProvider = (*HeadscaleStubProvider)(nil)
)

// HeadscaleStubProvider verifies P1 Headscale interface extensibility without leaking
// Tailscale-specific types into ControlPlaneReadProvider / ControlPlaneWriteProvider.
type HeadscaleStubProvider struct {
	Endpoint string
}

// Type returns the provider identifier "headscale".
func (h *HeadscaleStubProvider) Type() string {
	return "headscale"
}

// DiscoverNodes is reserved for P1 Headscale support (PRD D02, T47).
func (h *HeadscaleStubProvider) DiscoverNodes(ctx context.Context) ([]ControlPlaneNode, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("headscale node discovery reserved for P1: %w", ErrNotImplemented)
}

// CurrentDERPMap is reserved for P1 Headscale support (PRD D02, T47).
func (h *HeadscaleStubProvider) CurrentDERPMap(ctx context.Context) (DERPMapSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return DERPMapSnapshot{}, err
	}
	return DERPMapSnapshot{}, fmt.Errorf("headscale DERP map inspection reserved for P1: %w", ErrNotImplemented)
}

// GetPolicyWithETag is reserved for P1 Headscale DERP map config integration.
func (h *HeadscaleStubProvider) GetPolicyWithETag(ctx context.Context) ([]byte, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	return nil, "", fmt.Errorf("headscale policy/config retrieval reserved for P1: %w", ErrNotImplemented)
}

// PutPolicyIfMatch is reserved for P1 Headscale DERP map config integration.
func (h *HeadscaleStubProvider) PutPolicyIfMatch(ctx context.Context, _ []byte, _ string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("headscale conditional DERP map update reserved for P1: %w", ErrNotImplemented)
}

// OAuthConfig holds OAuth2 Client Credentials parameters for the Tailscale API.
// String, GoString, LogValue, and MarshalJSON redact ClientSecret unconditionally.
type OAuthConfig struct {
	TokenURL     string
	ClientID     string
	ClientSecret string
	Scopes       []string
}

// RedactedSummary returns a safe diagnostic representation without secrets.
func (c OAuthConfig) RedactedSummary() string {
	return fmt.Sprintf("client_id=%q token_url=%q scopes=%v client_secret=[REDACTED]",
		c.ClientID, c.TokenURL, c.Scopes)
}

// String implements fmt.Stringer with unconditional secret redaction.
func (c OAuthConfig) String() string { return c.RedactedSummary() }

// GoString implements fmt.GoStringer with unconditional secret redaction.
func (c OAuthConfig) GoString() string { return c.RedactedSummary() }

// LogValue implements slog.LogValuer with unconditional secret redaction.
func (c OAuthConfig) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("client_id", c.ClientID),
		slog.String("token_url", c.TokenURL),
		slog.Any("scopes", c.Scopes),
		slog.String("client_secret", "[REDACTED]"),
	)
}

// MarshalJSON ensures ClientSecret is never serialized in logs or diagnostics.
func (c OAuthConfig) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		TokenURL     string   `json:"token_url,omitempty"`
		ClientID     string   `json:"client_id"`
		ClientSecret string   `json:"client_secret"`
		Scopes       []string `json:"scopes"`
	}{
		TokenURL:     c.TokenURL,
		ClientID:     c.ClientID,
		ClientSecret: "[REDACTED]",
		Scopes:       c.Scopes,
	})
}

// OAuthToken wraps an obtained OAuth2 access token while guaranteeing the token value
// never appears in String, GoString, LogValue, MarshalJSON, or RedactedSummary outputs.
type OAuthToken struct {
	accessToken string
	TokenType   string
	ExpiresIn   int64
	Scopes      []string
	ObtainedAt  time.Time
}

// AccessToken returns the bearer token for explicit Authorization header construction.
func (t *OAuthToken) AccessToken() string {
	if t == nil {
		return ""
	}
	return t.accessToken
}

// RedactedSummary returns a safe metadata summary with access_token masked (PRD T40).
func (t *OAuthToken) RedactedSummary() string {
	if t == nil {
		return "<nil>"
	}
	return fmt.Sprintf("token_type=%q expires_in=%d scopes=%v access_token=[REDACTED]",
		t.TokenType, t.ExpiresIn, t.Scopes)
}

// String implements fmt.Stringer with unconditional token redaction.
func (t *OAuthToken) String() string { return t.RedactedSummary() }

// GoString implements fmt.GoStringer with unconditional token redaction.
func (t *OAuthToken) GoString() string { return t.RedactedSummary() }

// LogValue implements slog.LogValuer with unconditional token redaction.
func (t *OAuthToken) LogValue() slog.Value {
	if t == nil {
		return slog.StringValue("<nil>")
	}
	return slog.GroupValue(
		slog.String("token_type", t.TokenType),
		slog.Int64("expires_in", t.ExpiresIn),
		slog.Any("scopes", t.Scopes),
		slog.String("access_token", "[REDACTED]"),
	)
}

// MarshalJSON ensures access_token is never emitted in JSON logs or diagnostic exports.
func (t *OAuthToken) MarshalJSON() ([]byte, error) {
	if t == nil {
		return []byte("null"), nil
	}
	return json.Marshal(struct {
		TokenType   string   `json:"token_type"`
		ExpiresIn   int64    `json:"expires_in"`
		Scopes      []string `json:"scopes"`
		AccessToken string   `json:"access_token"`
	}{
		TokenType:   t.TokenType,
		ExpiresIn:   t.ExpiresIn,
		Scopes:      t.Scopes,
		AccessToken: "[REDACTED]",
	})
}

// ValidateOAuthScopes enforces the required minimum Tailscale OAuth scope set
// (policy_file, devices:core:read, devices:posture_attributes) and rejects empty,
// unknown, or overbroad scopes such as "all", "*", "auth_keys", or write "devices:core".
func ValidateOAuthScopes(scopes []string) ([]string, error) {
	if len(scopes) == 0 {
		return nil, fmt.Errorf("%w: scope list cannot be empty", ErrInvalidOAuthScope)
	}

	allowed := make(map[string]struct{}, len(RequiredOAuthScopes))
	for _, req := range RequiredOAuthScopes {
		allowed[req] = struct{}{}
	}

	seen := make(map[string]struct{}, len(scopes))
	normalized := make([]string, 0, len(scopes))
	for _, raw := range scopes {
		s := strings.TrimSpace(raw)
		if s == "" {
			return nil, fmt.Errorf("%w: blank scope entry is not permitted", ErrInvalidOAuthScope)
		}
		if strings.ContainsAny(s, " \t\r\n") {
			return nil, fmt.Errorf("%w: scope entry %q must be a single token", ErrInvalidOAuthScope, s)
		}
		switch s {
		case "all", "all:read", "all:write", "*", "auth_keys", "auth_keys:read", "devices:core", "devices":
			return nil, fmt.Errorf("%w: overbroad or privileged scope %q is forbidden (minimum privilege required)", ErrInvalidOAuthScope, s)
		}
		if _, ok := allowed[s]; !ok {
			return nil, fmt.Errorf("%w: unapproved scope %q outside required minimum set %v", ErrInvalidOAuthScope, s, RequiredOAuthScopes)
		}
		if _, dup := seen[s]; !dup {
			seen[s] = struct{}{}
			normalized = append(normalized, s)
		}
	}

	var missing []string
	for _, req := range RequiredOAuthScopes {
		if _, ok := seen[req]; !ok {
			missing = append(missing, req)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%w: missing required minimum scopes %v", ErrInvalidOAuthScope, missing)
	}

	slices.Sort(normalized)
	return normalized, nil
}

// FetchOAuthToken exchanges OAuth2 Client Credentials for an API bearer token while
// validating minimum least-privilege scopes and ensuring clientSecret/accessToken never
// appear in returned errors or redacted summaries.
func FetchOAuthToken(ctx context.Context, httpClient *http.Client, cfg OAuthConfig) (*OAuthToken, error) {
	if strings.TrimSpace(cfg.ClientID) == "" {
		return nil, errors.New("OAuth client_id is required")
	}
	if strings.TrimSpace(cfg.ClientSecret) == "" {
		return nil, errors.New("OAuth client_secret is required")
	}

	normalizedScopes, err := ValidateOAuthScopes(cfg.Scopes)
	if err != nil {
		return nil, redactError(err, cfg.ClientSecret)
	}

	tokenURL := strings.TrimSpace(cfg.TokenURL)
	if tokenURL == "" {
		tokenURL = DefaultTailscaleOAuthTokenURL
	}
	if _, err := validateControlPlaneURL(tokenURL); err != nil {
		return nil, redactError(err, cfg.ClientSecret)
	}

	form := url.Values{}
	form.Set("grant_type", "client_credentials")
	form.Set("client_id", cfg.ClientID)
	form.Set("client_secret", cfg.ClientSecret)
	form.Set("scope", strings.Join(normalizedScopes, " "))

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, redactError(fmt.Errorf("build OAuth token request: %w", err), cfg.ClientSecret)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	client := prepareHTTPClient(httpClient)
	resp, err := client.Do(req)
	if err != nil {
		return nil, redactError(fmt.Errorf("execute OAuth token exchange: %w", err), cfg.ClientSecret)
	}
	defer closeResponseBody(resp.Body)

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOAuthBodyBytes))
	if err != nil {
		return nil, redactError(fmt.Errorf("read OAuth token response: %w", err), cfg.ClientSecret)
	}

	if resp.StatusCode != http.StatusOK {
		safeBody := redactSecrets(strings.TrimSpace(string(body)), cfg.ClientSecret)
		return nil, fmt.Errorf("OAuth token endpoint returned HTTP %d: %s", resp.StatusCode, safeBody)
	}

	var parsed struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int64  `json:"expires_in"`
		Scope       string `json:"scope"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, redactError(fmt.Errorf("decode OAuth token response: %w", err), cfg.ClientSecret)
	}
	if strings.TrimSpace(parsed.AccessToken) == "" {
		return nil, redactError(errors.New("OAuth token response missing access_token"), cfg.ClientSecret)
	}

	grantedScopes := normalizedScopes
	if strings.TrimSpace(parsed.Scope) != "" {
		validatedGranted, scopeErr := ValidateOAuthScopes(strings.Fields(parsed.Scope))
		if scopeErr != nil {
			return nil, redactError(fmt.Errorf("server granted invalid OAuth scope set: %w", scopeErr), cfg.ClientSecret, parsed.AccessToken)
		}
		grantedScopes = validatedGranted
	}

	tokenType := parsed.TokenType
	if tokenType == "" {
		tokenType = "Bearer"
	}

	return &OAuthToken{
		accessToken: parsed.AccessToken,
		TokenType:   tokenType,
		ExpiresIn:   parsed.ExpiresIn,
		Scopes:      grantedScopes,
		ObtainedAt:  time.Now().UTC(),
	}, nil
}

// TailscalePolicyClient implements official Tailscale v2 HuJSON policy retrieval and
// ETag/If-Match conditional updates matching tailscale/tailscale v1.106.4 client/tailscale/acl.go.
type TailscalePolicyClient struct {
	baseURL    string
	tailnet    string
	token      string
	secrets    []string
	httpClient *http.Client
}

// NewTailscalePolicyClient constructs a TailscalePolicyClient using an existing bearer token.
func NewTailscalePolicyClient(baseURL, tailnet, bearerToken string, httpClient *http.Client) (*TailscalePolicyClient, error) {
	if strings.TrimSpace(tailnet) == "" {
		return nil, errors.New("tailnet identifier is required")
	}
	if strings.TrimSpace(bearerToken) == "" {
		return nil, errors.New("bearer token is required")
	}

	endpoint := strings.TrimSpace(baseURL)
	if endpoint == "" {
		endpoint = DefaultTailscaleAPIBaseURL
	}
	parsedURL, err := validateControlPlaneURL(endpoint)
	if err != nil {
		return nil, redactError(err, bearerToken)
	}
	normalizedBase := strings.TrimRight(parsedURL.String(), "/")

	return &TailscalePolicyClient{
		baseURL:    normalizedBase,
		tailnet:    tailnet,
		token:      bearerToken,
		secrets:    []string{bearerToken},
		httpClient: prepareHTTPClient(httpClient),
	}, nil
}

// NewTailscalePolicyClientWithOAuth obtains a scoped OAuth2 access token and initializes
// TailscalePolicyClient while ensuring clientSecret and accessToken remain redacted from
// all errors and diagnostics.
func NewTailscalePolicyClientWithOAuth(ctx context.Context, baseURL, tailnet string, oauthCfg OAuthConfig, httpClient *http.Client) (*TailscalePolicyClient, error) {
	tok, err := FetchOAuthToken(ctx, httpClient, oauthCfg)
	if err != nil {
		return nil, err
	}
	client, err := NewTailscalePolicyClient(baseURL, tailnet, tok.AccessToken(), httpClient)
	if err != nil {
		return nil, redactError(err, oauthCfg.ClientSecret, tok.AccessToken())
	}
	if oauthCfg.ClientSecret != "" {
		client.secrets = append(client.secrets, oauthCfg.ClientSecret)
	}
	return client, nil
}

// Type returns "tailscale".
func (c *TailscalePolicyClient) Type() string {
	return "tailscale"
}

// RedactedSummary returns a safe client summary without credential material.
func (c *TailscalePolicyClient) RedactedSummary() string {
	if c == nil {
		return "<nil>"
	}
	return fmt.Sprintf("provider=tailscale base_url=%q tailnet=%q token=[REDACTED]", c.baseURL, c.tailnet)
}

// String implements fmt.Stringer with secret redaction.
func (c *TailscalePolicyClient) String() string { return c.RedactedSummary() }

// GoString implements fmt.GoStringer with secret redaction.
func (c *TailscalePolicyClient) GoString() string { return c.RedactedSummary() }

// LogValue implements slog.LogValuer with secret redaction.
func (c *TailscalePolicyClient) LogValue() slog.Value {
	if c == nil {
		return slog.StringValue("<nil>")
	}
	return slog.GroupValue(
		slog.String("provider", "tailscale"),
		slog.String("base_url", c.baseURL),
		slog.String("tailnet", c.tailnet),
		slog.String("token", "[REDACTED]"),
	)
}

// GetPolicyHuJSON retrieves the raw Tailnet policy HuJSON, ETag, and warnings from
// GET /api/v2/tailnet/{tailnet}/acl?details=1 with Accept: application/hujson.
// Both JSON wrapper responses (`{"acl": <base64-bytes>, "warnings": [...]}`) and
// direct `application/hujson` bodies are supported.
func (c *TailscalePolicyClient) GetPolicyHuJSON(ctx context.Context) (raw []byte, etag string, warnings []string, err error) {
	endpoint := fmt.Sprintf("%s/api/v2/tailnet/%s/acl?details=1", c.baseURL, url.PathEscape(c.tailnet))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "", nil, c.sanitizeErr(fmt.Errorf("build GET policy request: %w", err))
	}
	req.Header.Set("Accept", "application/hujson")
	req.Header.Set("Authorization", "Bearer "+c.token)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, "", nil, c.sanitizeErr(fmt.Errorf("execute GET policy request: %w", err))
	}
	defer closeResponseBody(resp.Body)

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPolicyBodyBytes))
	if err != nil {
		return nil, "", nil, c.sanitizeErr(fmt.Errorf("read GET policy response: %w", err))
	}

	if resp.StatusCode != http.StatusOK {
		return nil, "", nil, c.sanitizeErr(fmt.Errorf("GET policy failed with HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body))))
	}

	etag = strings.TrimSpace(resp.Header.Get("ETag"))
	contentType := resp.Header.Get("Content-Type")
	mediaType, _, _ := mime.ParseMediaType(contentType)

	if strings.EqualFold(mediaType, "application/hujson") {
		if _, parseErr := hujson.Parse(body); parseErr != nil {
			return nil, "", nil, c.sanitizeErr(fmt.Errorf("invalid HuJSON in response body: %w", parseErr))
		}
		return body, etag, nil, nil
	}

	// Standard tailscale/tailscale client/tailscale/acl.go ?details=1 JSON wrapper:
	// {"acl": "<base64-encoded HuJSON bytes>", "warnings": [...]}
	var probe map[string]json.RawMessage
	if json.Unmarshal(body, &probe) == nil {
		if _, hasACL := probe["acl"]; hasACL {
			var wrapper struct {
				ACL      []byte   `json:"acl"`
				Warnings []string `json:"warnings"`
			}
			if unmErr := json.Unmarshal(body, &wrapper); unmErr != nil {
				return nil, "", nil, c.sanitizeErr(fmt.Errorf("decode wrapped ACLHuJSON response: %w", unmErr))
			}
			if _, parseErr := hujson.Parse(wrapper.ACL); parseErr != nil {
				return nil, "", nil, c.sanitizeErr(fmt.Errorf("invalid HuJSON inside wrapped acl field: %w", parseErr))
			}
			return wrapper.ACL, etag, wrapper.Warnings, nil
		}
	}

	// Fallback: non-JSON wrapper or plain JSON/HuJSON policy body without Content-Type=application/hujson.
	if _, parseErr := hujson.Parse(body); parseErr != nil {
		return nil, "", nil, c.sanitizeErr(fmt.Errorf("unrecognized policy response body (not valid HuJSON or ACL wrapper): %w", parseErr))
	}
	return body, etag, nil, nil
}

// GetPolicyWithETag satisfies ControlPlaneWriteProvider.
func (c *TailscalePolicyClient) GetPolicyWithETag(ctx context.Context) ([]byte, string, error) {
	raw, etag, _, err := c.GetPolicyHuJSON(ctx)
	return raw, etag, err
}

// PutPolicyHuJSONIfMatch conditionally updates the Tailnet policy using
// POST /api/v2/tailnet/{tailnet}/acl with mandatory If-Match header.
// Missing ETag is rejected client-side before sending any HTTP request, and HTTP 412
// returns wrapped ErrPolicyConflict without retrying.
func (c *TailscalePolicyClient) PutPolicyHuJSONIfMatch(ctx context.Context, raw []byte, etag string) (newETag string, err error) {
	trimmedETag := strings.TrimSpace(etag)
	if trimmedETag == "" {
		return "", ErrMissingETag
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", errors.New("refusing to upload empty HuJSON policy (control plane replaces ACL with default template)")
	}
	doc, parseErr := hujson.Parse(raw)
	if parseErr != nil {
		return "", c.sanitizeErr(fmt.Errorf("refusing to upload invalid HuJSON policy: %w", parseErr))
	}
	rootObj, isObj := doc.Value.(*hujson.Object)
	if !isObj || len(rootObj.Members) == 0 {
		return "", errors.New("refusing to upload non-object or empty `{}` HuJSON policy (control plane replaces ACL with default template)")
	}

	endpoint := fmt.Sprintf("%s/api/v2/tailnet/%s/acl", c.baseURL, url.PathEscape(c.tailnet))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return "", c.sanitizeErr(fmt.Errorf("build POST policy request: %w", err))
	}
	req.Header.Set("Content-Type", "application/hujson")
	req.Header.Set("Accept", "application/hujson")
	req.Header.Set("If-Match", trimmedETag)
	req.Header.Set("Authorization", "Bearer "+c.token)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", c.sanitizeErr(fmt.Errorf("execute POST policy request: %w", err))
	}
	defer closeResponseBody(resp.Body)

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPolicyBodyBytes))
	if err != nil {
		return "", c.sanitizeErr(fmt.Errorf("read POST policy response: %w", err))
	}

	if resp.StatusCode == http.StatusPreconditionFailed {
		return "", c.sanitizeErr(fmt.Errorf("conditional update rejected by control plane (status=%d): %w", resp.StatusCode, ErrPolicyConflict))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", c.sanitizeErr(fmt.Errorf("POST policy failed with HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body))))
	}

	return strings.TrimSpace(resp.Header.Get("ETag")), nil
}

// PutPolicyIfMatch satisfies ControlPlaneWriteProvider.
func (c *TailscalePolicyClient) PutPolicyIfMatch(ctx context.Context, raw []byte, etag string) (string, error) {
	return c.PutPolicyHuJSONIfMatch(ctx, raw, etag)
}

// RollbackManagedDERP performs a conditional compensating rollback of regionID:
// it re-reads the latest policy and ETag, patches prev (or removes regionID if prev == nil)
// leaving all unmanaged content/comments intact, and submits with If-Match.
// On concurrent modification (HTTP 412), it aborts with wrapped ErrPolicyConflict.
func (c *TailscalePolicyClient) RollbackManagedDERP(ctx context.Context, regionID int, prev *ManagedDERPRegion) (string, error) {
	if err := ValidateRegionID(regionID); err != nil {
		return "", err
	}
	if prev != nil && prev.RegionID != regionID {
		return "", fmt.Errorf("%w: rollback prev.RegionID (%d) does not match regionID (%d)", ErrInvalidDERPConfig, prev.RegionID, regionID)
	}
	if prev != nil {
		if err := ValidateManagedDERPRegion(*prev); err != nil {
			return "", err
		}
	}

	latestRaw, latestETag, _, err := c.GetPolicyHuJSON(ctx)
	if err != nil {
		return "", fmt.Errorf("rollback re-read latest policy: %w", err)
	}
	if strings.TrimSpace(latestETag) == "" {
		return "", fmt.Errorf("rollback aborted: %w", ErrMissingETag)
	}

	var updated []byte
	if prev == nil {
		updated, err = RemoveManagedDERPRegion(latestRaw, regionID)
		if errors.Is(err, ErrRegionNotFound) {
			// Region already absent on control plane; safe no-op without extra write.
			return latestETag, nil
		}
		if err != nil {
			return "", fmt.Errorf("rollback remove region %d: %w", regionID, err)
		}
	} else {
		updated, err = PatchManagedDERPRegion(latestRaw, *prev)
		if err != nil {
			return "", fmt.Errorf("rollback restore region %d: %w", regionID, err)
		}
	}

	newETag, err := c.PutPolicyHuJSONIfMatch(ctx, updated, latestETag)
	if err != nil {
		return "", err
	}
	return newETag, nil
}

// DiscoverNodes queries GET /api/v2/tailnet/{tailnet}/devices to satisfy ControlPlaneReadProvider.
func (c *TailscalePolicyClient) DiscoverNodes(ctx context.Context) ([]ControlPlaneNode, error) {
	endpoint := fmt.Sprintf("%s/api/v2/tailnet/%s/devices", c.baseURL, url.PathEscape(c.tailnet))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, c.sanitizeErr(fmt.Errorf("build GET devices request: %w", err))
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, c.sanitizeErr(fmt.Errorf("execute GET devices request: %w", err))
	}
	defer closeResponseBody(resp.Body)

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPolicyBodyBytes))
	if err != nil {
		return nil, c.sanitizeErr(fmt.Errorf("read GET devices response: %w", err))
	}
	if resp.StatusCode != http.StatusOK {
		return nil, c.sanitizeErr(fmt.Errorf("GET devices failed with HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body))))
	}

	var payload struct {
		Devices []ControlPlaneNode `json:"devices"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, c.sanitizeErr(fmt.Errorf("decode devices response: %w", err))
	}
	return payload.Devices, nil
}

// CurrentDERPMap reads the Tailnet policy and extracts a vendor-neutral DERPMapSnapshot.
func (c *TailscalePolicyClient) CurrentDERPMap(ctx context.Context) (DERPMapSnapshot, error) {
	raw, _, _, err := c.GetPolicyHuJSON(ctx)
	if err != nil {
		return DERPMapSnapshot{}, err
	}
	std, err := hujson.Standardize(bytes.Clone(raw))
	if err != nil {
		return DERPMapSnapshot{}, c.sanitizeErr(fmt.Errorf("standardize policy HuJSON: %w", err))
	}

	var policy struct {
		DERPMap *struct {
			OmitDefaultRegions bool                       `json:"omitDefaultRegions"`
			Regions            map[string]json.RawMessage `json:"regions"`
		} `json:"derpMap"`
	}
	if err := json.Unmarshal(std, &policy); err != nil {
		return DERPMapSnapshot{}, c.sanitizeErr(fmt.Errorf("decode policy derpMap: %w", err))
	}

	snap := DERPMapSnapshot{
		Regions: make(map[int]ManagedDERPRegion),
	}
	if policy.DERPMap == nil {
		return snap, nil
	}
	snap.OmitDefaultRegions = policy.DERPMap.OmitDefaultRegions
	for idStr, regionRaw := range policy.DERPMap.Regions {
		trimmed := bytes.TrimSpace(regionRaw)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			continue
		}
		id, convErr := strconv.Atoi(idStr)
		if convErr != nil {
			continue
		}
		var region ManagedDERPRegion
		if unmErr := json.Unmarshal(trimmed, &region); unmErr != nil {
			return DERPMapSnapshot{}, c.sanitizeErr(fmt.Errorf("decode region %s: %w", idStr, unmErr))
		}
		if region.RegionID == 0 {
			region.RegionID = id
		}
		snap.Regions[id] = region
	}
	return snap, nil
}

func (c *TailscalePolicyClient) sanitizeErr(err error) error {
	if err == nil {
		return nil
	}
	return redactError(err, c.secrets...)
}

func prepareHTTPClient(base *http.Client) *http.Client {
	if base == nil {
		return &http.Client{
			Timeout:   30 * time.Second,
			Transport: pinHTTP11Transport(nil),
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return ErrRedirectBlocked
			},
		}
	}
	clone := *base
	if clone.Timeout == 0 {
		clone.Timeout = 30 * time.Second
	}
	clone.Transport = pinHTTP11Transport(clone.Transport)
	if clone.CheckRedirect == nil {
		clone.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
			return ErrRedirectBlocked
		}
	}
	return &clone
}

func pinHTTP11Transport(rt http.RoundTripper) http.RoundTripper {
	if rt == nil {
		if dt, ok := http.DefaultTransport.(*http.Transport); ok {
			tr := dt.Clone()
			tr.ForceAttemptHTTP2 = false
			tr.TLSNextProto = make(map[string]func(string, *tls.Conn) http.RoundTripper)
			return tr
		}
		return nil
	}
	if tr, ok := rt.(*http.Transport); ok {
		cloned := tr.Clone()
		cloned.ForceAttemptHTTP2 = false
		cloned.TLSNextProto = make(map[string]func(string, *tls.Conn) http.RoundTripper)
		return cloned
	}
	return rt
}

func validateControlPlaneURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid control plane URL: %w", err)
	}
	if u.Host == "" {
		return nil, errors.New("control plane URL must include host")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return u, nil
	case "http":
		if isLoopbackHost(u.Hostname()) {
			return u, nil
		}
		return nil, fmt.Errorf("%w: scheme %q for host %q", ErrInsecureTransport, u.Scheme, u.Hostname())
	default:
		return nil, fmt.Errorf("unsupported control plane URL scheme %q", u.Scheme)
	}
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func redactSecrets(text string, secrets ...string) string {
	out := text
	for _, s := range secrets {
		if s != "" {
			out = strings.ReplaceAll(out, s, "[REDACTED]")
		}
	}
	out = tskeyPattern.ReplaceAllString(out, "[REDACTED]")
	out = bearerPattern.ReplaceAllString(out, "Bearer [REDACTED]")
	return out
}

func redactError(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	orig := err.Error()
	redacted := redactSecrets(orig, secrets...)
	if redacted == orig {
		return err
	}
	// Preserve sentinel matching when possible while replacing any secret text in the message.
	var matched []error
	for _, sentinel := range []error{
		ErrMissingETag,
		ErrPolicyConflict,
		ErrInvalidOAuthScope,
		ErrInsecureTransport,
		ErrNotImplemented,
		ErrRedirectBlocked,
		ErrInvalidRegionID,
		ErrInvalidDERPConfig,
		ErrUnmanagedPolicyModified,
		ErrRegionNotFound,
	} {
		if errors.Is(err, sentinel) {
			matched = append(matched, sentinel)
		}
	}
	if len(matched) == 1 {
		return fmt.Errorf("%s: %w", redacted, matched[0])
	}
	return errors.New(redacted)
}

func closeResponseBody(body io.ReadCloser) {
	if body != nil {
		_ = body.Close()
	}
}
