// Package g06derprunner implements Phase 0 Gate G06 prototypes for the
// allowlisted DERP Runner policy, same-revision tailscaled verification checks,
// port/certificate validation, secret redaction, and the T80 Dead Man's Switch
// deployment and auto-rollback state machine.
package g06derprunner

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	// DefaultManagedRoot is the default filesystem root permitted for DERP Runner operations.
	DefaultManagedRoot = "/var/lib/tailnet-observer-derp"

	// MinManagedRegionID is the inclusive lower bound for managed custom DERP regions (PRD 9.3).
	MinManagedRegionID = 900

	// MaxManagedRegionID is the inclusive upper bound for managed custom DERP regions (PRD 9.3).
	MaxManagedRegionID = 999

	// DefaultDERPPort is the standard DERP TLS TCP port (PRD 9.5.1).
	DefaultDERPPort = 443

	// DefaultSTUNPort is the standard STUN UDP port (PRD 9.5.1).
	DefaultSTUNPort = 3478

	// RedactedPlaceholder replaces secret values in logs, args, and summaries (PRD T40).
	RedactedPlaceholder = "[REDACTED]"
)

var (
	// ErrActionNotAllowed indicates an action outside the 9-action Runner whitelist (docs/DERP.md §5.2).
	ErrActionNotAllowed = errors.New("runner action not in allowlist")

	// ErrInvalidIdentifier indicates an empty or unsafe identifier (JobID, ResourceID, AuthorizationID).
	ErrInvalidIdentifier = errors.New("invalid runner identifier")

	// ErrShellExecutionForbidden indicates an attempt to run free-form shell commands (PRD 9.3, AT17).
	ErrShellExecutionForbidden = errors.New("free-form shell execution is forbidden")

	// ErrShellMetacharacter indicates dangerous shell metacharacters in runner inputs (AT17).
	ErrShellMetacharacter = errors.New("shell metacharacters detected in input")

	// ErrPathTraversal indicates path traversal segments ("..") in a path or argument (AT17).
	ErrPathTraversal = errors.New("path traversal sequence detected")

	// ErrPathOutsideManagedRoot indicates a filesystem path outside the managed Runner root (AT17).
	ErrPathOutsideManagedRoot = errors.New("path is outside configured managed root")

	// ErrArbitraryContainerForbidden indicates arbitrary container/image/mount/unit execution (AT17).
	ErrArbitraryContainerForbidden = errors.New("arbitrary container, mount, or host service operation is forbidden")

	// ErrMissingPinnedArtifact indicates install/upgrade lacked a pinned version or SHA-256 digest.
	ErrMissingPinnedArtifact = errors.New("pinned version and SHA-256 digest are required")

	// ErrInvalidRegionID indicates a DERP region ID outside 900-999.
	ErrInvalidRegionID = errors.New("region ID must be within 900-999")

	// ErrOmitDefaultRegionsForbidden indicates an attempt to rewrite omitDefaultRegions (docs/DERP.md §3).
	ErrOmitDefaultRegionsForbidden = errors.New("modifying omitDefaultRegions is forbidden")

	// ErrInvalidHostname indicates an invalid domain name for DERP deployment.
	ErrInvalidHostname = errors.New("invalid DERP domain name")

	// ErrBareIPNotAllowed indicates a bare IPv4/IPv6 address instead of a domain name (PRD 9.3).
	ErrBareIPNotAllowed = errors.New("bare IP address deployment is not supported; valid domain required")

	// ErrProxyTopologyForbidden indicates unsupported Cloudflare Tunnel or HTTP reverse proxy fronting DERP (PRD 9.5).
	ErrProxyTopologyForbidden = errors.New("Cloudflare Tunnel or HTTP proxy fronting derper is forbidden")

	// ErrInvalidPort indicates a port outside 1..65535.
	ErrInvalidPort = errors.New("port must be between 1 and 65535")

	// ErrPortCollision is reserved for same-transport port collisions (TCP DERP and UDP STUN may share a port number).
	ErrPortCollision = errors.New("ports on the same transport must not collide")

	// ErrInsecureCertMode indicates an invalid, HTTP fallback, or disabled TLS certificate mode.
	ErrInsecureCertMode = errors.New("insecure or unsupported TLS certificate mode")

	// ErrNonStandardPortRequiresManualCert indicates DERPPort != 443 without -certmode=manual (PRD 9.5.1, AT18).
	ErrNonStandardPortRequiresManualCert = errors.New("non-443 DERP TCP port requires certmode=manual")

	// ErrCertDirRequired indicates certmode=manual without a managed certificate directory.
	ErrCertDirRequired = errors.New("certmode=manual requires a managed certificate directory")

	// ErrRevisionMismatch indicates derper and co-located tailscaled git revisions do not match (PRD 9.3, AT18).
	ErrRevisionMismatch = errors.New("derper and co-located tailscaled must share the same git revision")

	// ErrInvalidTailscaledSocket indicates a non-local, non-Unix, or remote TCP/Server socket path (AT18).
	ErrInvalidTailscaledSocket = errors.New("tailscaled socket must be a local Unix domain socket path")

	// ErrVerifyClientsRequired indicates --verify-clients was disabled, risking an open relay (PRD T71).
	ErrVerifyClientsRequired = errors.New("verify_clients must be enabled for managed DERP deployment")
)

// RunnerAction enumerates the exact 9 allowlisted Runner operations (docs/DERP.md §5.2).
type RunnerAction string

const (
	ActionPreflight   RunnerAction = "preflight"
	ActionInstall     RunnerAction = "install"
	ActionConfigure   RunnerAction = "configure"
	ActionStart       RunnerAction = "start"
	ActionStop        RunnerAction = "stop"
	ActionHealthcheck RunnerAction = "healthcheck"
	ActionUpgrade     RunnerAction = "upgrade"
	ActionRollback    RunnerAction = "rollback"
	ActionRemove      RunnerAction = "remove"
)

var allowedRunnerActions = map[RunnerAction]struct{}{
	ActionPreflight:   {},
	ActionInstall:     {},
	ActionConfigure:   {},
	ActionStart:       {},
	ActionStop:        {},
	ActionHealthcheck: {},
	ActionUpgrade:     {},
	ActionRollback:    {},
	ActionRemove:      {},
}

// AllRunnerActions returns all 9 allowlisted Runner actions in deterministic order.
func AllRunnerActions() []RunnerAction {
	return []RunnerAction{
		ActionPreflight,
		ActionInstall,
		ActionConfigure,
		ActionStart,
		ActionStop,
		ActionHealthcheck,
		ActionUpgrade,
		ActionRollback,
		ActionRemove,
	}
}

// IsValid checks whether the action is in the 9-action allowlist.
func (a RunnerAction) IsValid() bool {
	_, ok := allowedRunnerActions[a]
	return ok
}

// RunnerActionRequest represents a bounded, allowlisted action dispatched to a DERP Runner.
type RunnerActionRequest struct {
	Action          RunnerAction `json:"action"`
	JobID           string       `json:"job_id"`
	ResourceID      string       `json:"resource_id"`
	AuthorizationID string       `json:"authorization_id"`
	ManagedRoot     string       `json:"managed_root,omitempty"`
	TargetPath      string       `json:"target_path,omitempty"`
	ConfigPath      string       `json:"config_path,omitempty"`
	CertPath        string       `json:"cert_path,omitempty"`
	Version         string       `json:"version,omitempty"`
	ArtifactSHA256  string       `json:"artifact_sha256,omitempty"`
	ContainerImage  string       `json:"container_image,omitempty"`
	MountPaths      []string     `json:"mount_paths,omitempty"`
	TargetUnit      string       `json:"target_unit,omitempty"`
	ShellCommand    string       `json:"shell_command,omitempty"`
	Args            []string     `json:"args,omitempty"`
}

// CertMode describes the TLS certificate provisioning mode for derper (PRD 9.5.1).
type CertMode string

const (
	CertModeLetsEncrypt CertMode = "letsencrypt"
	CertModeManual      CertMode = "manual"
)

// DERPDeploymentSpec defines the target parameters for a managed DERP node deployment or upgrade.
type DERPDeploymentSpec struct {
	RegionID                int      `json:"region_id"`
	RegionCode              string   `json:"region_code"`
	RegionName              string   `json:"region_name"`
	Hostname                string   `json:"hostname"`
	DERPPort                int      `json:"derp_port"`
	STUNPort                int      `json:"stun_port"`
	CertMode                CertMode `json:"cert_mode"`
	CertDir                 string   `json:"cert_dir,omitempty"`
	ACMEProvider            string   `json:"acme_provider,omitempty"`
	ManagedRoot             string   `json:"managed_root,omitempty"`
	BehindCloudflareTunnel  bool     `json:"behind_cloudflare_tunnel"`
	BehindHTTPProxy         bool     `json:"behind_http_proxy"`
	OmitDefaultRegions      bool     `json:"omit_default_regions"`
	VerifyClients           bool     `json:"verify_clients"`
	DerperRevision          string   `json:"derper_revision"`
	LocalTailscaledRevision string   `json:"local_tailscaled_revision"`
	TailscaledSocketPath    string   `json:"tailscaled_socket_path"`
	TargetVersion           string   `json:"target_version"`

	// Sensitive credentials MUST NEVER be serialized into state snapshots, plans, logs, or telemetry (T40).
	DNS01APIToken      string `json:"-"`
	VerifierTagAuthKey string `json:"-"`
	PrivateKeyPEM      string `json:"-"`
}

var (
	safeIdentRe      = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)
	safeRevisionRe   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)
	sha256HexRe      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	pinnedImageRe    = regexp.MustCompile(`^(ghcr\.io/molicherry/tailnet-observer-derper|ghcr\.io/tailscale/derper)@sha256:[0-9a-f]{64}$`)
	hostnameLabelRe  = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
	managedUnitRe    = regexp.MustCompile(`^tailnet-observer-(derp|verifier)-[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}(?:\.service)?$`)
	tskeySecretRe    = regexp.MustCompile(`tskey-[A-Za-z0-9_-]+`)
	cfTokenSecretRe  = regexp.MustCompile(`(?i)cf_[A-Za-z0-9_-]{8,}`)
	pemPrivateKeyRe  = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	keyValueSecretRe = regexp.MustCompile(`(?i)(token|secret|password|auth_key|api_key)=([^\s&"']+)`)
)

var forbiddenShellExecutables = map[string]struct{}{
	"sh":         {},
	"bash":       {},
	"zsh":        {},
	"dash":       {},
	"ash":        {},
	"ksh":        {},
	"csh":        {},
	"cmd":        {},
	"cmd.exe":    {},
	"powershell": {},
	"pwsh":       {},
	"docker":     {},
	"podman":     {},
	"kubectl":    {},
	"nsenter":    {},
}

var forbiddenContainerFlags = map[string]struct{}{
	"--privileged":   {},
	"--pid=host":     {},
	"--net=host":     {},
	"--network=host": {},
	"--ipc=host":     {},
	"--cap-add":      {},
	"--volume":       {},
	"-v":             {},
	"--mount":        {},
	"--entrypoint":   {},
}

// ValidateRunnerCommand strictly validates a RunnerActionRequest against the 9-action
// whitelist, managed root containment, path traversal protection, shell metacharacter
// rejection, and container/service execution boundaries (docs/DERP.md §5.2, AT17).
func ValidateRunnerCommand(req RunnerActionRequest) error {
	if !req.Action.IsValid() {
		return fmt.Errorf("%w: %q", ErrActionNotAllowed, req.Action)
	}
	if req.ShellCommand != "" {
		return ErrShellExecutionForbidden
	}

	if err := validateSafeIdentifier("job_id", req.JobID); err != nil {
		return err
	}
	if err := validateSafeIdentifier("resource_id", req.ResourceID); err != nil {
		return err
	}
	if err := validateSafeIdentifier("authorization_id", req.AuthorizationID); err != nil {
		return err
	}

	managedRoot, err := validateManagedRoot(req.ManagedRoot)
	if err != nil {
		return err
	}

	// Scan all scalar fields for shell metacharacters before path/policy checks.
	scalarFields := []struct {
		name  string
		value string
	}{
		{"version", req.Version},
		{"artifact_sha256", req.ArtifactSHA256},
		{"container_image", req.ContainerImage},
		{"target_unit", req.TargetUnit},
		{"target_path", req.TargetPath},
		{"config_path", req.ConfigPath},
		{"cert_path", req.CertPath},
	}
	for _, f := range scalarFields {
		if containsShellMetachar(f.value) {
			return fmt.Errorf("%w in %s", ErrShellMetacharacter, f.name)
		}
	}

	if req.TargetUnit != "" && !managedUnitRe.MatchString(req.TargetUnit) {
		return fmt.Errorf("%w: target unit %q is not a managed observer unit", ErrArbitraryContainerForbidden, req.TargetUnit)
	}

	if req.ContainerImage != "" {
		if !pinnedImageRe.MatchString(req.ContainerImage) {
			return fmt.Errorf("%w: unapproved or unpinned image %q", ErrArbitraryContainerForbidden, req.ContainerImage)
		}
	}

	for i, m := range req.MountPaths {
		if containsShellMetachar(m) {
			return fmt.Errorf("%w in mount_paths[%d]", ErrShellMetacharacter, i)
		}
		if hasPathTraversal(m) {
			return fmt.Errorf("%w in mount_paths[%d]", ErrPathTraversal, i)
		}
		src := strings.SplitN(m, ":", 2)[0]
		if !filepath.IsAbs(src) || !isWithinRoot(managedRoot, src) {
			return fmt.Errorf("%w: mount source %q must reside within managed root %q", ErrArbitraryContainerForbidden, src, managedRoot)
		}
	}

	pathFields := []struct {
		name string
		path string
	}{
		{"target_path", req.TargetPath},
		{"config_path", req.ConfigPath},
		{"cert_path", req.CertPath},
	}
	for _, pf := range pathFields {
		if pf.path == "" {
			continue
		}
		if err := validateManagedPath(managedRoot, pf.name, pf.path); err != nil {
			return err
		}
	}

	for i, arg := range req.Args {
		if err := validateRunnerArg(managedRoot, i, arg); err != nil {
			return err
		}
	}

	switch req.Action {
	case ActionInstall, ActionUpgrade:
		if req.Version == "" || strings.EqualFold(req.Version, "latest") || !safeRevisionRe.MatchString(req.Version) {
			return fmt.Errorf("%w: invalid or unpinned version %q", ErrMissingPinnedArtifact, req.Version)
		}
		if !sha256HexRe.MatchString(req.ArtifactSHA256) {
			return fmt.Errorf("%w: artifact_sha256 must be 64 lowercase hex characters", ErrMissingPinnedArtifact)
		}
	case ActionConfigure:
		if req.ConfigPath == "" && req.TargetPath == "" {
			return fmt.Errorf("%w: configure requires config_path or target_path within managed root", ErrPathOutsideManagedRoot)
		}
	}

	return nil
}

func validateSafeIdentifier(field, val string) error {
	if containsShellMetachar(val) {
		return fmt.Errorf("%w in %s", ErrShellMetacharacter, field)
	}
	if strings.Contains(val, "..") || !safeIdentRe.MatchString(val) {
		return fmt.Errorf("%w: %s", ErrInvalidIdentifier, field)
	}
	return nil
}

func validateManagedRoot(raw string) (string, error) {
	if raw == "" {
		return DefaultManagedRoot, nil
	}
	if containsShellMetachar(raw) {
		return "", fmt.Errorf("%w in managed_root", ErrShellMetacharacter)
	}
	if hasPathTraversal(raw) {
		return "", fmt.Errorf("%w in managed_root", ErrPathTraversal)
	}
	if !filepath.IsAbs(raw) {
		return "", fmt.Errorf("%w: managed_root must be absolute", ErrPathOutsideManagedRoot)
	}
	clean := filepath.Clean(raw)
	// Never permit system root or top-level OS directories as managed root.
	disallowedRoots := map[string]struct{}{
		"/": {}, "/etc": {}, "/usr": {}, "/bin": {}, "/sbin": {},
		"/var": {}, "/var/run": {}, "/run": {}, "/proc": {}, "/sys": {}, "/dev": {}, "/tmp": {},
	}
	if _, bad := disallowedRoots[clean]; bad {
		return "", fmt.Errorf("%w: managed_root %q cannot be a system directory", ErrPathOutsideManagedRoot, clean)
	}
	return clean, nil
}

func validateManagedPath(managedRoot, field, raw string) error {
	if hasPathTraversal(raw) {
		return fmt.Errorf("%w in %s", ErrPathTraversal, field)
	}
	if !filepath.IsAbs(raw) {
		return fmt.Errorf("%w: %s must be an absolute path inside %s", ErrPathOutsideManagedRoot, field, managedRoot)
	}
	if !isWithinRoot(managedRoot, raw) {
		return fmt.Errorf("%w: %s (%q) is outside %s", ErrPathOutsideManagedRoot, field, raw, managedRoot)
	}
	return nil
}

func validateRunnerArg(managedRoot string, idx int, arg string) error {
	if arg == "" {
		return fmt.Errorf("%w: empty arg at index %d", ErrInvalidIdentifier, idx)
	}
	if containsShellMetachar(arg) {
		return fmt.Errorf("%w in args[%d]", ErrShellMetacharacter, idx)
	}
	if hasPathTraversal(arg) {
		return fmt.Errorf("%w in args[%d]", ErrPathTraversal, idx)
	}

	lower := strings.ToLower(arg)
	base := strings.ToLower(filepath.Base(arg))
	if _, forbidden := forbiddenShellExecutables[lower]; forbidden {
		return fmt.Errorf("%w: shell/container executable %q forbidden in args", ErrShellExecutionForbidden, arg)
	}
	if _, forbidden := forbiddenShellExecutables[base]; forbidden && strings.Contains(arg, "/") {
		return fmt.Errorf("%w: shell/container executable %q forbidden in args", ErrShellExecutionForbidden, arg)
	}

	flagKey := lower
	if eq := strings.IndexByte(lower, '='); eq >= 0 {
		flagKey = lower[:eq]
	}
	if _, forbidden := forbiddenContainerFlags[flagKey]; forbidden {
		return fmt.Errorf("%w: container flag %q is forbidden", ErrArbitraryContainerForbidden, flagKey)
	}

	// Check raw path arguments and --flag=/path arguments.
	checkVal := arg
	if eq := strings.IndexByte(arg, '='); eq >= 0 {
		checkVal = arg[eq+1:]
	}
	if strings.HasPrefix(checkVal, "/") || strings.Contains(checkVal, `\`) {
		if !filepath.IsAbs(checkVal) || !isWithinRoot(managedRoot, checkVal) {
			return fmt.Errorf("%w: argument path %q is outside managed root %s", ErrPathOutsideManagedRoot, checkVal, managedRoot)
		}
	}
	return nil
}

func containsShellMetachar(s string) bool {
	if s == "" {
		return false
	}
	for _, seq := range []string{";", "|", "&", "`", "$(", "${", ">", "<", "\n", "\r", "\x00"} {
		if strings.Contains(s, seq) {
			return true
		}
	}
	return false
}

func hasPathTraversal(p string) bool {
	if p == "" {
		return false
	}
	if strings.Contains(p, `\`) {
		return true
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return strings.Contains(p, "..")
}

func isWithinRoot(cleanRoot, rawTarget string) bool {
	if !filepath.IsAbs(rawTarget) {
		return false
	}
	cleanTarget := filepath.Clean(rawTarget)
	rel, err := filepath.Rel(cleanRoot, cleanTarget)
	if err != nil {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

// ValidateDERPDeploymentSpec enforces PRD 9.3, 9.5, 9.5.1, 9.6 and AT18 constraints:
// region 900..999, non-empty valid domain (rejecting bare IPs and Cloudflare Tunnel/HTTP proxies),
// non-colliding ports, -certmode=manual when DERPPort != 443, same-revision tailscaled,
// and local Unix socket path.
func ValidateDERPDeploymentSpec(spec DERPDeploymentSpec) error {
	if spec.RegionID < MinManagedRegionID || spec.RegionID > MaxManagedRegionID {
		return fmt.Errorf("%w: got %d", ErrInvalidRegionID, spec.RegionID)
	}
	if spec.OmitDefaultRegions {
		return ErrOmitDefaultRegionsForbidden
	}
	if spec.BehindCloudflareTunnel || spec.BehindHTTPProxy {
		return ErrProxyTopologyForbidden
	}

	if err := validateDomainHostname(spec.Hostname); err != nil {
		return err
	}

	if spec.DERPPort < 1 || spec.DERPPort > 65535 {
		return fmt.Errorf("%w: derp_port=%d", ErrInvalidPort, spec.DERPPort)
	}
	if spec.STUNPort < 1 || spec.STUNPort > 65535 {
		return fmt.Errorf("%w: stun_port=%d", ErrInvalidPort, spec.STUNPort)
	}
	// DERP serves TLS/TCP while STUN serves UDP, so sharing the same port number
	// (e.g. TCP+UDP 28454 verified in G06 §3.3) is valid and does not collide.

	managedRoot, err := validateManagedRoot(spec.ManagedRoot)
	if err != nil {
		return err
	}

	switch spec.CertMode {
	case CertModeLetsEncrypt:
		if spec.DERPPort != DefaultDERPPort {
			return fmt.Errorf("%w: derp_port=%d cannot use certmode=%s", ErrNonStandardPortRequiresManualCert, spec.DERPPort, spec.CertMode)
		}
		if spec.CertDir != "" {
			if containsShellMetachar(spec.CertDir) {
				return fmt.Errorf("%w in cert_dir", ErrShellMetacharacter)
			}
			if err := validateManagedPath(managedRoot, "cert_dir", spec.CertDir); err != nil {
				return err
			}
		}
	case CertModeManual:
		if spec.CertDir == "" {
			return ErrCertDirRequired
		}
		if containsShellMetachar(spec.CertDir) {
			return fmt.Errorf("%w in cert_dir", ErrShellMetacharacter)
		}
		if err := validateManagedPath(managedRoot, "cert_dir", spec.CertDir); err != nil {
			return err
		}
	default:
		if spec.DERPPort != DefaultDERPPort {
			return fmt.Errorf("%w: derp_port=%d requires certmode=manual (got %q)", ErrNonStandardPortRequiresManualCert, spec.DERPPort, spec.CertMode)
		}
		return fmt.Errorf("%w: cert_mode=%q", ErrInsecureCertMode, spec.CertMode)
	}

	if !spec.VerifyClients {
		return ErrVerifyClientsRequired
	}

	if containsShellMetachar(spec.DerperRevision) || !safeRevisionRe.MatchString(spec.DerperRevision) {
		return fmt.Errorf("%w: invalid derper_revision", ErrRevisionMismatch)
	}
	if containsShellMetachar(spec.LocalTailscaledRevision) || !safeRevisionRe.MatchString(spec.LocalTailscaledRevision) {
		return fmt.Errorf("%w: invalid local_tailscaled_revision", ErrRevisionMismatch)
	}
	if spec.DerperRevision != spec.LocalTailscaledRevision {
		return fmt.Errorf("%w: derper=%s vs tailscaled=%s", ErrRevisionMismatch, spec.DerperRevision, spec.LocalTailscaledRevision)
	}

	if err := validateLocalUnixSocket(spec.TailscaledSocketPath); err != nil {
		return err
	}

	if containsShellMetachar(spec.TargetVersion) || !safeRevisionRe.MatchString(spec.TargetVersion) {
		return fmt.Errorf("%w: invalid target_version", ErrMissingPinnedArtifact)
	}
	if containsShellMetachar(spec.RegionCode) || containsShellMetachar(spec.RegionName) || containsShellMetachar(spec.ACMEProvider) {
		return fmt.Errorf("%w in spec metadata", ErrShellMetacharacter)
	}

	return nil
}

func validateDomainHostname(host string) error {
	if host == "" {
		return fmt.Errorf("%w: hostname is empty", ErrInvalidHostname)
	}
	if containsShellMetachar(host) {
		return fmt.Errorf("%w in hostname", ErrShellMetacharacter)
	}
	trimmedBracket := strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if _, err := netip.ParseAddr(trimmedBracket); err == nil {
		return fmt.Errorf("%w: %q", ErrBareIPNotAllowed, host)
	}
	if net.ParseIP(trimmedBracket) != nil {
		return fmt.Errorf("%w: %q", ErrBareIPNotAllowed, host)
	}

	if strings.ContainsAny(host, " \t/\\:@?#") || len(host) > 253 {
		return fmt.Errorf("%w: %q", ErrInvalidHostname, host)
	}

	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return fmt.Errorf("%w: %q must be a fully qualified domain name", ErrInvalidHostname, host)
	}
	for _, label := range labels {
		if !hostnameLabelRe.MatchString(label) {
			return fmt.Errorf("%w: invalid label %q", ErrInvalidHostname, label)
		}
	}
	tld := labels[len(labels)-1]
	if len(tld) < 2 || isAllDigits(tld) {
		return fmt.Errorf("%w: invalid TLD %q", ErrInvalidHostname, tld)
	}
	return nil
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func validateLocalUnixSocket(sock string) error {
	if sock == "" {
		return fmt.Errorf("%w: empty socket path", ErrInvalidTailscaledSocket)
	}
	if containsShellMetachar(sock) {
		return fmt.Errorf("%w in tailscaled_socket_path", ErrShellMetacharacter)
	}
	if hasPathTraversal(sock) {
		return fmt.Errorf("%w in tailscaled_socket_path", ErrPathTraversal)
	}
	if strings.Contains(sock, "://") || strings.Contains(sock, ":") || strings.ContainsAny(sock, " \t") {
		return fmt.Errorf("%w: remote host or URI scheme is forbidden (%q)", ErrInvalidTailscaledSocket, sock)
	}
	if !strings.HasPrefix(sock, "/") {
		return fmt.Errorf("%w: path must be absolute (%q)", ErrInvalidTailscaledSocket, sock)
	}
	if !strings.HasSuffix(sock, ".sock") && !strings.HasSuffix(sock, ".socket") {
		return fmt.Errorf("%w: socket path must end with .sock or .socket (%q)", ErrInvalidTailscaledSocket, sock)
	}
	return nil
}

// Sanitized returns a copy of DERPDeploymentSpec with all sensitive credential fields cleared.
func (s DERPDeploymentSpec) Sanitized() DERPDeploymentSpec {
	s.DNS01APIToken = ""
	s.VerifierTagAuthKey = ""
	s.PrivateKeyPEM = ""
	return s
}

// ComputePlanDigest returns a deterministic SHA-256 hex digest of all structural plan fields,
// explicitly excluding rotatable secret credentials (PRD 9.5.1, T40).
func (s DERPDeploymentSpec) ComputePlanDigest() string {
	var buf []byte
	buf = appendLenField(buf, strconv.Itoa(s.RegionID))
	buf = appendLenField(buf, s.RegionCode)
	buf = appendLenField(buf, s.RegionName)
	buf = appendLenField(buf, strings.ToLower(s.Hostname))
	buf = appendLenField(buf, strconv.Itoa(s.DERPPort))
	buf = appendLenField(buf, strconv.Itoa(s.STUNPort))
	buf = appendLenField(buf, string(s.CertMode))
	buf = appendLenField(buf, filepath.Clean(s.CertDir))
	buf = appendLenField(buf, s.ACMEProvider)
	root := s.ManagedRoot
	if root == "" {
		root = DefaultManagedRoot
	}
	buf = appendLenField(buf, filepath.Clean(root))
	buf = appendLenField(buf, strconv.FormatBool(s.BehindCloudflareTunnel))
	buf = appendLenField(buf, strconv.FormatBool(s.BehindHTTPProxy))
	buf = appendLenField(buf, strconv.FormatBool(s.OmitDefaultRegions))
	buf = appendLenField(buf, strconv.FormatBool(s.VerifyClients))
	buf = appendLenField(buf, s.DerperRevision)
	buf = appendLenField(buf, s.LocalTailscaledRevision)
	buf = appendLenField(buf, filepath.Clean(s.TailscaledSocketPath))
	buf = appendLenField(buf, s.TargetVersion)
	sum := sha256.Sum256(buf)
	return hex.EncodeToString(sum[:])
}

func appendLenField(buf []byte, v string) []byte {
	buf = strconv.AppendInt(buf, int64(len(v)), 10)
	buf = append(buf, ':')
	buf = append(buf, v...)
	buf = append(buf, '|')
	return buf
}

// RenderDerperArgs renders the deterministic, non-secret command-line arguments for derper.
func (s DERPDeploymentSpec) RenderDerperArgs() ([]string, error) {
	if err := ValidateDERPDeploymentSpec(s); err != nil {
		return nil, err
	}
	args := []string{
		"-hostname=" + s.Hostname,
		fmt.Sprintf("-a=:%d", s.DERPPort),
	}
	if s.DERPPort != DefaultDERPPort {
		args = append(args, "-http-port=-1")
	}
	args = append(args,
		"-stun",
		fmt.Sprintf("-stun-port=%d", s.STUNPort),
		"-certmode="+string(s.CertMode),
	)
	if s.CertMode == CertModeManual {
		args = append(args, "-certdir="+filepath.Clean(s.CertDir))
	}
	if s.VerifyClients {
		args = append(args, "-verify-clients")
	}
	return args, nil
}

// RenderSanitizedSummary renders a human-readable, T40-compliant sanitized deployment summary
// ensuring DNS-01 API tokens, tag auth keys, and private keys are never leaked.
func (s DERPDeploymentSpec) RenderSanitizedSummary() string {
	secrets := []string{s.DNS01APIToken, s.VerifierTagAuthKey, s.PrivateKeyPEM}
	dnsTokenStatus := "<unset>"
	if s.DNS01APIToken != "" {
		dnsTokenStatus = RedactedPlaceholder
	}
	tagAuthStatus := "<unset>"
	if s.VerifierTagAuthKey != "" {
		tagAuthStatus = RedactedPlaceholder
	}
	privKeyStatus := "<unset>"
	if s.PrivateKeyPEM != "" {
		privKeyStatus = RedactedPlaceholder
	}

	argsStr := "<invalid-spec>"
	if args, err := s.RenderDerperArgs(); err == nil {
		argsStr = strings.Join(args, " ")
	}

	lines := []string{
		fmt.Sprintf("region_id=%d region_code=%s", s.RegionID, s.RegionCode),
		fmt.Sprintf("hostname=%s derp_port=%d stun_port=%d", s.Hostname, s.DERPPort, s.STUNPort),
		fmt.Sprintf("cert_mode=%s cert_dir=%s acme_provider=%s", s.CertMode, s.CertDir, s.ACMEProvider),
		fmt.Sprintf("derper_revision=%s local_tailscaled_revision=%s", s.DerperRevision, s.LocalTailscaledRevision),
		fmt.Sprintf("tailscaled_socket=%s verify_clients=%t", s.TailscaledSocketPath, s.VerifyClients),
		fmt.Sprintf("target_version=%s plan_digest=%s", s.TargetVersion, s.ComputePlanDigest()),
		fmt.Sprintf("derper_args=%s", argsStr),
		fmt.Sprintf("dns01_api_token=%s verifier_tag_auth_key=%s private_key_pem=%s", dnsTokenStatus, tagAuthStatus, privKeyStatus),
	}
	return RedactSecrets(strings.Join(lines, "\n"), secrets...)
}

// RedactSecrets masks explicit secrets and common credential patterns (T40).
func RedactSecrets(input string, extraSecrets ...string) string {
	out := input
	// Sort longer secrets first so partial prefixes do not leave fragments unredacted.
	sorted := make([]string, 0, len(extraSecrets))
	for _, sec := range extraSecrets {
		if sec != "" {
			sorted = append(sorted, sec)
		}
	}
	sort.Slice(sorted, func(i, j int) bool {
		return len(sorted[i]) > len(sorted[j])
	})
	for _, sec := range sorted {
		out = strings.ReplaceAll(out, sec, RedactedPlaceholder)
	}
	out = pemPrivateKeyRe.ReplaceAllString(out, RedactedPlaceholder)
	out = tskeySecretRe.ReplaceAllString(out, RedactedPlaceholder)
	out = cfTokenSecretRe.ReplaceAllString(out, RedactedPlaceholder)
	out = keyValueSecretRe.ReplaceAllString(out, "$1="+RedactedPlaceholder)
	return out
}
