package protocol

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

var (
	ErrConflictingCredentials   = errors.New("multiple mutually exclusive credentials supplied")
	ErrMissingCredentials       = errors.New("client credential (token, bootstrap_token, or token_ref) is required")
	ErrInvalidObserverConfig    = errors.New("invalid observer configuration")
	ErrInsecureTransportConfig  = errors.New("plaintext HTTP telemetry is restricted to verified Tailnet targets (PRD D06, T54)")
	ErrInvalidInboundConfig     = errors.New("invalid inbound forward configuration (PRD T81, AT35)")
	ErrInboundAllowLANForbidden = errors.New("allow-lan is forbidden on Tailscale inbound forwarding (PRD T81, AT35)")
	ErrInboundFunnelForbidden   = errors.New("public exposure (ListenFunnel) is forbidden on Tailscale inbound forwarding (PRD T81, AT35)")
	ErrDuplicateInboundPort     = errors.New("duplicate TCP listen_port in inbound forward rules")
)

// CredentialMode identifies which mutually exclusive client credential is active (PROTOCOL.md §4).
type CredentialMode string

const (
	CredentialModeNone           CredentialMode = "none"
	CredentialModeToken          CredentialMode = "token"
	CredentialModeBootstrapToken CredentialMode = "bootstrap_token"
	CredentialModeTokenRef       CredentialMode = "token_ref"
)

// CredentialInput captures the three mutually exclusive Agent authentication inputs
// (PROTOCOL.md §4: token | bootstrap_token | token_ref) and optional Tailscale auth key.
type CredentialInput struct {
	Token            SecretString `json:"token,omitempty"`
	BootstrapToken   SecretString `json:"bootstrap_token,omitempty"`
	TokenRef         string       `json:"token_ref,omitempty"`
	TailscaleAuthKey SecretString `json:"tailscale_auth_key,omitempty"`
}

// Mode returns the single configured client credential mode, or ErrConflictingCredentials
// if more than one of {token, bootstrap_token, token_ref} is provided.
func (c CredentialInput) Mode() (CredentialMode, error) {
	count := 0
	mode := CredentialModeNone
	if c.Token.IsSet() {
		count++
		mode = CredentialModeToken
	}
	if c.BootstrapToken.IsSet() {
		count++
		mode = CredentialModeBootstrapToken
	}
	if strings.TrimSpace(c.TokenRef) != "" {
		count++
		mode = CredentialModeTokenRef
	}
	if count > 1 {
		return CredentialModeNone, fmt.Errorf("%w: supply at most one of token, bootstrap_token, or token_ref", ErrConflictingCredentials)
	}
	return mode, nil
}

// Validate enforces mutual exclusion and requires one credential when required is true.
func (c CredentialInput) Validate(required bool) error {
	mode, err := c.Mode()
	if err != nil {
		return err
	}
	if required && mode == CredentialModeNone {
		return ErrMissingCredentials
	}
	return nil
}

// Scrub clears all embedded in-memory secrets.
func (c *CredentialInput) Scrub() {
	if c == nil {
		return
	}
	c.Token.Clear()
	c.BootstrapToken.Clear()
	c.TokenRef = ""
	c.TailscaleAuthKey.Clear()
}

// ObserverConfig controls embedded/standalone telemetry collection and transport,
// completely decoupled from proxies[].inbounds forwarding availability (D07, T44, T73, T81).
type ObserverConfig struct {
	Enabled             bool          `json:"enabled"`
	Mode                AgentMode     `json:"mode,omitempty"`
	ServerBaseURL       string        `json:"server_base_url,omitempty"`
	ServerTailnetIP     string        `json:"server_tailnet_ip,omitempty"`
	ServerNodeID        string        `json:"server_node_id,omitempty"`
	AllowTailnetHTTP    bool          `json:"allow_tailnet_http,omitempty"`
	ProbeMode           ProbeMode     `json:"probe_mode,omitempty"`
	MemoryQueueCapacity int           `json:"memory_queue_capacity,omitempty"`
	DiskSpoolDir        string        `json:"disk_spool_dir,omitempty"`
	DiskSpoolMaxBytes   int64         `json:"disk_spool_max_bytes,omitempty"`
	DiskSpoolRetention  time.Duration `json:"disk_spool_retention,omitempty"`
}

// Validate enforces telemetry security & resource bounds only when Enabled is true.
// When Enabled is false, validation always returns nil so disabled telemetry never
// blocks inbound forwarding (PRD T81, AT35).
func (o ObserverConfig) Validate() error {
	if !o.Enabled {
		return nil
	}
	if o.Mode != "" && !o.Mode.IsValid() {
		return fmt.Errorf("%w: invalid agent mode %q", ErrInvalidObserverConfig, o.Mode)
	}
	if o.ProbeMode != "" && !o.ProbeMode.IsValid() {
		return fmt.Errorf("%w: invalid probe mode %q", ErrInvalidObserverConfig, o.ProbeMode)
	}
	if o.MemoryQueueCapacity < 0 || o.MemoryQueueCapacity > MaxMemoryQueueEvents {
		return fmt.Errorf("%w: memory_queue_capacity %d outside [0, %d]", ErrInvalidObserverConfig, o.MemoryQueueCapacity, MaxMemoryQueueEvents)
	}
	if o.DiskSpoolMaxBytes < 0 || o.DiskSpoolMaxBytes > DefaultDiskSpoolBytes {
		return fmt.Errorf("%w: disk_spool_max_bytes %d exceeds hard budget %d", ErrInvalidObserverConfig, o.DiskSpoolMaxBytes, DefaultDiskSpoolBytes)
	}
	if o.DiskSpoolRetention < 0 || o.DiskSpoolRetention > DefaultDiskSpoolRetention {
		return fmt.Errorf("%w: disk_spool_retention %s exceeds hard budget %s", ErrInvalidObserverConfig, o.DiskSpoolRetention, DefaultDiskSpoolRetention)
	}

	rawURL := strings.TrimSpace(o.ServerBaseURL)
	if rawURL == "" {
		return fmt.Errorf("%w: server_base_url is required when observer is enabled", ErrInvalidObserverConfig)
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("%w: invalid server_base_url %q", ErrInvalidObserverConfig, RedactSecrets(rawURL))
	}

	host := parsed.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil {
		if IsFakeIP(ip) {
			return fmt.Errorf("%w: server_base_url uses forbidden FakeIP %s", ErrFakeIPForbidden, ip.Unmap())
		}
	}

	var tailnetIP netip.Addr
	if rawTIP := strings.TrimSpace(o.ServerTailnetIP); rawTIP != "" {
		tailnetIP, err = ValidateServerTailnetIP(rawTIP)
		if err != nil {
			return err
		}
	}

	switch strings.ToLower(parsed.Scheme) {
	case "https":
		// HTTPS allowed for Scheme C (or with validated ServerTailnetIP override).
	case "http":
		// Scheme A allows HTTP strictly when bound to a verified Tailnet IP endpoint.
		if !o.AllowTailnetHTTP {
			return fmt.Errorf("%w: set allow_tailnet_http=true with a valid Tailnet IP for Scheme A", ErrInsecureTransportConfig)
		}
		if hostIP, err := netip.ParseAddr(host); err == nil {
			if !IsTailnetIP(hostIP) {
				return fmt.Errorf("%w: HTTP endpoint IP %s is not a Tailnet CGNAT/ULA address", ErrInsecureTransportConfig, hostIP)
			}
		} else if !tailnetIP.IsValid() {
			return fmt.Errorf("%w: HTTP endpoint %q requires an explicit valid server_tailnet_ip", ErrInsecureTransportConfig, host)
		}
	default:
		return fmt.Errorf("%w: unsupported URL scheme %q", ErrInvalidObserverConfig, parsed.Scheme)
	}
	return nil
}

// InboundForwardRule configures bounded TCP loopback port forwarding over an
// existing embedded tsnet.Server (PRD D07, T44, T81, AT35; ADR-0002).
type InboundForwardRule struct {
	Name          string `json:"name,omitempty"`
	Protocol      string `json:"protocol"`
	ListenPort    int    `json:"listen_port"`
	Target        string `json:"target"`
	AllowLAN      bool   `json:"allow_lan,omitempty"`
	ListenFunnel  bool   `json:"listen_funnel,omitempty"`
	MaxConcurrent int    `json:"max_concurrent,omitempty"`
}

// Validate enforces all T81 / AT35 security guardrails on a single inbound rule:
//   - Only "tcp" protocol permitted in v1
//   - Valid listen port (1..65535)
//   - Target MUST be a literal loopback IP:port (127.0.0.0/8 or [::1]:port); hostnames ("localhost") forbidden
//   - AllowLAN and ListenFunnel strictly forbidden
func (r InboundForwardRule) Validate() error {
	if r.AllowLAN {
		return ErrInboundAllowLANForbidden
	}
	if r.ListenFunnel {
		return ErrInboundFunnelForbidden
	}
	proto := strings.ToLower(strings.TrimSpace(r.Protocol))
	if proto == "" {
		proto = "tcp"
	}
	if proto != "tcp" {
		return fmt.Errorf("%w: unsupported protocol %q (only \"tcp\" is permitted in v1)", ErrInvalidInboundConfig, r.Protocol)
	}
	if err := ParseStrictPort(r.ListenPort); err != nil {
		return fmt.Errorf("%w: listen_port: %w", ErrInvalidInboundConfig, err)
	}
	if _, err := ParseLiteralLoopbackHostPort(r.Target); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidInboundConfig, err)
	}
	if r.MaxConcurrent < 0 || r.MaxConcurrent > 4096 {
		return fmt.Errorf("%w: max_concurrent %d outside [0, 4096]", ErrInvalidInboundConfig, r.MaxConcurrent)
	}
	return nil
}

// ValidateInboundRules verifies each rule and prevents conflicting duplicate TCP listen ports.
func ValidateInboundRules(rules []InboundForwardRule) error {
	seenPorts := make(map[int]struct{}, len(rules))
	for i, r := range rules {
		if err := r.Validate(); err != nil {
			return fmt.Errorf("inbounds[%d]: %w", i, err)
		}
		if _, dup := seenPorts[r.ListenPort]; dup {
			return fmt.Errorf("%w: tcp listen_port %d", ErrDuplicateInboundPort, r.ListenPort)
		}
		seenPorts[r.ListenPort] = struct{}{}
	}
	return nil
}

// EmbeddedTailscaleConfig captures subscription-direct Mihomo Tailscale proxy configuration
// where Observer telemetry and Inbound TCP forwarding remain strictly decoupled (T81, AT35).
type EmbeddedTailscaleConfig struct {
	ProxyName   string               `json:"proxy_name"`
	Binding     TailnetBinding       `json:"binding,omitempty"`
	Credentials CredentialInput      `json:"credentials,omitempty"`
	Observer    ObserverConfig       `json:"observer,omitempty"`
	Inbounds    []InboundForwardRule `json:"inbounds,omitempty"`
}

// Validate validates Credentials, Observer, and Inbounds independently so disabling
// Observer never invalidates valid Inbounds, and omitting Inbounds never disables Observer.
func (c EmbeddedTailscaleConfig) Validate() error {
	if strings.TrimSpace(c.ProxyName) == "" {
		return fmt.Errorf("%w: proxy_name is required", ErrInvalidTailnetBinding)
	}
	if err := c.Credentials.Validate(c.Observer.Enabled); err != nil {
		return err
	}
	if err := c.Observer.Validate(); err != nil {
		return err
	}
	if err := ValidateInboundRules(c.Inbounds); err != nil {
		return err
	}
	if c.Observer.Enabled && (strings.TrimSpace(c.Binding.ControlURL) != "" || strings.TrimSpace(c.Binding.TailnetID) != "" || strings.TrimSpace(c.Binding.NodeID) != "") {
		if err := c.Binding.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// EffectiveInboundRules validates and returns inbound rules independent of c.Observer.Enabled (T81).
func (c EmbeddedTailscaleConfig) EffectiveInboundRules() ([]InboundForwardRule, error) {
	if err := ValidateInboundRules(c.Inbounds); err != nil {
		return nil, err
	}
	out := make([]InboundForwardRule, len(c.Inbounds))
	copy(out, c.Inbounds)
	return out, nil
}

// IsObserverActive validates c.Observer and c.Credentials independent of c.Inbounds.
func (c EmbeddedTailscaleConfig) IsObserverActive() (bool, error) {
	if !c.Observer.Enabled {
		return false, nil
	}
	if err := c.Credentials.Validate(true); err != nil {
		return false, err
	}
	if err := c.Observer.Validate(); err != nil {
		return false, err
	}
	return true, nil
}
