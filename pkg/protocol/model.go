package protocol

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Frozen v1 schema version, compatibility window, and hard resource quotas
// (PROTOCOL.md §1, §6.2; PRD §12.1; ADR-0003).
const (
	CurrentSchemaVersion      = 1
	MinSupportedSchemaVersion = 1
	MaxSupportedSchemaVersion = 1

	// Frozen §6.2 wire and per-agent limits.
	MaxBatchEvents            = 512
	MaxCompressedBatchBytes   = 1 << 20 // 1 MiB compressed upload cap
	MaxUncompressedBatchBytes = 4 << 20 // 4 MiB uncompressed decode limit (zip-bomb defense)
	MaxFieldLength            = 4096    // 4 KiB per free-text string field
	MaxAgentEventsPerSec      = 100     // sustained per-agent telemetry quota
	MaxDiagnosticFindings     = 64

	// Frozen PRD §12.1 client buffer defaults.
	DefaultMemoryQueueEvents  = 1024
	MaxMemoryQueueEvents      = 16384
	DefaultDiskSpoolBytes     = int64(64) << 20 // 64 MiB
	DefaultDiskSpoolRetention = 24 * time.Hour
)

var (
	ErrUnsupportedSchemaVersion = errors.New("unsupported telemetry schema version")
	ErrInvalidBatchPayload      = errors.New("invalid telemetry batch payload")
	ErrPayloadTooLarge          = errors.New("telemetry payload exceeds hard byte limit")
	ErrBatchTooManyEvents       = errors.New("telemetry batch exceeds MaxBatchEvents")
	ErrFieldTooLong             = errors.New("telemetry string field exceeds MaxFieldLength")
	ErrInvalidEvent             = errors.New("invalid telemetry event")
	ErrInvalidTailnetBinding    = errors.New("invalid tailnet binding")
	ErrInvalidIdempotencyKey    = errors.New("invalid telemetry idempotency key")
	ErrInvalidCounterDedupKey   = errors.New("invalid counter deduplication key")
)

// NegotiateSchemaVersion validates whether version falls inside the supported
// v1 schema compatibility window [MinSupportedSchemaVersion, MaxSupportedSchemaVersion]
// (VERSIONING.md).
func NegotiateSchemaVersion(version int) (int, error) {
	if version < MinSupportedSchemaVersion || version > MaxSupportedSchemaVersion {
		return 0, fmt.Errorf("%w: got %d, supported window [%d, %d]",
			ErrUnsupportedSchemaVersion, version, MinSupportedSchemaVersion, MaxSupportedSchemaVersion)
	}
	return version, nil
}

// PathType enumerates normalized overlay transport paths (PROTOCOL.md §5.1).
type PathType string

const (
	PathTypeDirectIPv4 PathType = "direct_ipv4"
	PathTypeDirectIPv6 PathType = "direct_ipv6"
	PathTypeDERP       PathType = "derp"
	PathTypePeerRelay  PathType = "peer_relay"
	PathTypeMixed      PathType = "mixed"
	PathTypeUnknown    PathType = "unknown"
)

// IsValid reports whether p is a canonical PathType.
func (p PathType) IsValid() bool {
	switch p {
	case PathTypeDirectIPv4, PathTypeDirectIPv6, PathTypeDERP, PathTypePeerRelay, PathTypeMixed, PathTypeUnknown:
		return true
	default:
		return false
	}
}

// NormalizeUpstreamPathType maps upstream magicsock path labels (including
// peer_relay_ipv4 / peer_relay_ipv6 from 0001-magicsock-observer-hooks.patch)
// onto the canonical PathType enum.
func NormalizeUpstreamPathType(raw string) PathType {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "direct_ipv4":
		return PathTypeDirectIPv4
	case "direct_ipv6":
		return PathTypeDirectIPv6
	case "derp":
		return PathTypeDERP
	case "peer_relay", "peer_relay_ipv4", "peer_relay_ipv6":
		return PathTypePeerRelay
	case "mixed":
		return PathTypeMixed
	default:
		return PathTypeUnknown
	}
}

// ActivityState classifies traffic activity on a peer link (PROTOCOL.md §5.1).
type ActivityState string

const (
	ActivityActive      ActivityState = "active"
	ActivityIdle        ActivityState = "idle"
	ActivityNegotiating ActivityState = "negotiating"
	ActivityUnknown     ActivityState = "unknown"
)

// IsValid reports whether a is a canonical ActivityState.
func (a ActivityState) IsValid() bool {
	switch a {
	case ActivityActive, ActivityIdle, ActivityNegotiating, ActivityUnknown:
		return true
	default:
		return false
	}
}

// ReachabilityState classifies observed probe/link reachability (PROTOCOL.md §5.1).
type ReachabilityState string

const (
	ReachabilityReachable   ReachabilityState = "reachable"
	ReachabilityTimeout     ReachabilityState = "timeout"
	ReachabilityUnreachable ReachabilityState = "unreachable"
	ReachabilityUntested    ReachabilityState = "untested"
)

// IsValid reports whether r is a canonical ReachabilityState.
func (r ReachabilityState) IsValid() bool {
	switch r {
	case ReachabilityReachable, ReachabilityTimeout, ReachabilityUnreachable, ReachabilityUntested:
		return true
	default:
		return false
	}
}

// LifecycleState captures host/VPN runtime lifecycle distinct from collector connectivity (T67).
type LifecycleState string

const (
	LifecycleRunning            LifecycleState = "running"
	LifecycleStopped            LifecycleState = "stopped"
	LifecycleReloading          LifecycleState = "reloading"
	LifecycleSuspended          LifecycleState = "suspended"
	LifecycleSuspendedSuspected LifecycleState = "suspended_suspected"
	LifecycleUnknown            LifecycleState = "unknown"
)

// IsValid reports whether l is a canonical LifecycleState.
func (l LifecycleState) IsValid() bool {
	switch l {
	case LifecycleRunning, LifecycleStopped, LifecycleReloading, LifecycleSuspended, LifecycleSuspendedSuspected, LifecycleUnknown:
		return true
	default:
		return false
	}
}

// ReportingState represents telemetry collector health independent of VPN state (T67).
type ReportingState string

const (
	ReportingHealthy     ReportingState = "healthy"
	ReportingUnavailable ReportingState = "unavailable"
	ReportingUnknown     ReportingState = "unknown"
)

// IsValid reports whether r is a canonical ReportingState.
func (r ReportingState) IsValid() bool {
	switch r {
	case ReportingHealthy, ReportingUnavailable, ReportingUnknown:
		return true
	default:
		return false
	}
}

// FreshnessState classifies sample freshness (PROTOCOL.md §5.1).
type FreshnessState string

const (
	FreshnessFresh   FreshnessState = "fresh"
	FreshnessStale   FreshnessState = "stale"
	FreshnessMissing FreshnessState = "missing"
)

// IsValid reports whether f is a canonical FreshnessState.
func (f FreshnessState) IsValid() bool {
	switch f {
	case FreshnessFresh, FreshnessStale, FreshnessMissing:
		return true
	default:
		return false
	}
}

// EvidenceSource classifies how an observation was acquired (PROTOCOL.md §5.1).
type EvidenceSource string

const (
	SourceObserved   EvidenceSource = "observed"
	SourceProbed     EvidenceSource = "probed"
	SourceInferred   EvidenceSource = "inferred"
	SourceConfigured EvidenceSource = "configured"
	SourceUnknown    EvidenceSource = "unknown"
)

// IsValid reports whether s is a canonical EvidenceSource.
func (s EvidenceSource) IsValid() bool {
	switch s {
	case SourceObserved, SourceProbed, SourceInferred, SourceConfigured, SourceUnknown:
		return true
	default:
		return false
	}
}

// AgentMode enumerates the supported collector deployment shapes (PRD D02, §6.2).
type AgentMode string

const (
	AgentModeLite     AgentMode = "agent-lite"
	AgentModeFull     AgentMode = "agent-full"
	AgentModeEmbedded AgentMode = "agent-embedded"
)

// IsValid reports whether m is a recognized AgentMode.
func (m AgentMode) IsValid() bool {
	switch m {
	case AgentModeLite, AgentModeFull, AgentModeEmbedded:
		return true
	default:
		return false
	}
}

// ProbeMode governs active probing budgets (PRD §6.5.1, T79).
type ProbeMode string

const (
	ProbeModePassive  ProbeMode = "passive"
	ProbeModeAdaptive ProbeMode = "adaptive"
	ProbeModeSurvey   ProbeMode = "survey"
)

// IsValid reports whether m is a canonical ProbeMode.
func (m ProbeMode) IsValid() bool {
	switch m {
	case ProbeModePassive, ProbeModeAdaptive, ProbeModeSurvey:
		return true
	default:
		return false
	}
}

// TransportMode records the active telemetry transport mechanism (PRD D06, §8.1).
type TransportMode string

const (
	TransportModeUnknown                  TransportMode = "unknown"
	TransportModeSchemeATailnetHTTP       TransportMode = "scheme_a_tailnet_http"
	TransportModeSchemeCPublicDomainHTTPS TransportMode = "scheme_c_public_domain_https"
	TransportModeTunnelPublicFallback     TransportMode = "tunnel_public_fallback"
)

// OfflineCacheStatus tracks local client buffering health (PRD §12.1).
type OfflineCacheStatus string

const (
	OfflineCacheEmpty           OfflineCacheStatus = "empty"
	OfflineCacheBuffering       OfflineCacheStatus = "buffering"
	OfflineCacheDegradedDropped OfflineCacheStatus = "degraded_dropped"
	OfflineCacheUnsupported     OfflineCacheStatus = "unsupported"
)

// Severity grades event importance and drives priority eviction in SDK queues.
type Severity string

const (
	SeverityDebug    Severity = "debug"
	SeverityInfo     Severity = "info"
	SeverityWarn     Severity = "warn"
	SeverityError    Severity = "error"
	SeverityCritical Severity = "critical"
)

// IsValid reports whether s is a canonical Severity.
func (s Severity) IsValid() bool {
	switch s {
	case SeverityDebug, SeverityInfo, SeverityWarn, SeverityError, SeverityCritical:
		return true
	default:
		return false
	}
}

// Priority returns an integer rank for bounded queue eviction (higher retained longer).
func (s Severity) Priority() int {
	switch s {
	case SeverityCritical:
		return 5
	case SeverityError:
		return 4
	case SeverityWarn:
		return 3
	case SeverityInfo:
		return 2
	case SeverityDebug:
		return 1
	default:
		return 0
	}
}

// ArbitrationCause classifies causal driver attribution (PRD T78).
type ArbitrationCause string

const (
	ArbitrationCauseNone             ArbitrationCause = "none"
	ArbitrationCauseUnderlayConnect  ArbitrationCause = "underlay_connect"
	ArbitrationCauseOverlayHandshake ArbitrationCause = "overlay_handshake"
)

// IsValid reports whether c is a valid ArbitrationCause.
func (c ArbitrationCause) IsValid() bool {
	switch c {
	case ArbitrationCauseNone, ArbitrationCauseUnderlayConnect, ArbitrationCauseOverlayHandshake:
		return true
	default:
		return false
	}
}

// Rank returns precedence weight: overlay_handshake > underlay_connect > none.
func (c ArbitrationCause) Rank() int {
	switch c {
	case ArbitrationCauseOverlayHandshake:
		return 2
	case ArbitrationCauseUnderlayConnect:
		return 1
	default:
		return 0
	}
}

// ArbitrateCause resolves competing cause attributions strictly honoring
// T78 precedence: overlay_handshake > underlay_connect > none.
func ArbitrateCause(existing, candidate ArbitrationCause) ArbitrationCause {
	if candidate.Rank() > existing.Rank() {
		return candidate
	}
	return existing
}

// ArbitrationOutcome describes multi-collector arbitration results (PROTOCOL.md §3).
type ArbitrationOutcome string

const (
	ArbitrationSingleObserved   ArbitrationOutcome = "single_observed"
	ArbitrationDualCorroborated ArbitrationOutcome = "dual_corroborated"
	ArbitrationConflict         ArbitrationOutcome = "conflict"
)

// CollectorSample represents one collector's observed path reading for T78 arbitration.
type CollectorSample struct {
	AgentID     string
	Mode        AgentMode
	Source      EvidenceSource
	PathType    PathType
	ObservedAt  time.Time
	Freshness   FreshnessState
	Confidence  CausalConfidence
	Comparable  bool
	ValidWindow bool
}

func collectorPriority(s CollectorSample) int {
	// Fresh/observed Full & Embedded core readings outrank Lite polling & inferred readings.
	modeRank := 0
	switch s.Mode {
	case AgentModeFull, AgentModeEmbedded:
		modeRank = 30
	case AgentModeLite:
		modeRank = 20
	}
	sourceRank := 0
	switch s.Source {
	case SourceObserved:
		sourceRank = 3
	case SourceProbed:
		sourceRank = 2
	case SourceInferred, SourceConfigured:
		sourceRank = 1
	}
	return modeRank + sourceRank
}

// ArbitrationDecision holds the selected winner and conflict state for T78.
type ArbitrationDecision struct {
	Winner  CollectorSample
	Outcome ArbitrationOutcome
	Reason  string
}

// ArbitrateCollectorSamples resolves two samples from independent collectors on
// the same peer direction and time window per PROTOCOL.md §3:
//   - Stale high-priority samples MUST NOT override fresh low-priority samples;
//   - Incomparable or contradictory equally fresh samples preserve evidence and flag conflict.
func ArbitrateCollectorSamples(a, b CollectorSample, freshnessWindow time.Duration) ArbitrationDecision {
	if !a.ValidWindow && b.ValidWindow {
		return ArbitrationDecision{Winner: b, Outcome: ArbitrationSingleObserved, Reason: "candidate_valid_window"}
	}
	if !b.ValidWindow {
		return ArbitrationDecision{Winner: a, Outcome: ArbitrationSingleObserved, Reason: "primary_valid_window"}
	}

	// Freshness always dominates priority (PROTOCOL.md §3).
	aStale := a.Freshness == FreshnessStale || a.Freshness == FreshnessMissing
	bStale := b.Freshness == FreshnessStale || b.Freshness == FreshnessMissing
	if !aStale && bStale {
		return ArbitrationDecision{Winner: a, Outcome: ArbitrationSingleObserved, Reason: "fresh_beats_stale"}
	}
	if aStale && !bStale {
		return ArbitrationDecision{Winner: b, Outcome: ArbitrationSingleObserved, Reason: "fresh_beats_stale"}
	}

	if freshnessWindow > 0 && !a.ObservedAt.IsZero() && !b.ObservedAt.IsZero() {
		delta := a.ObservedAt.Sub(b.ObservedAt)
		if delta > freshnessWindow {
			return ArbitrationDecision{Winner: a, Outcome: ArbitrationSingleObserved, Reason: "newer_sample_within_window"}
		}
		if -delta > freshnessWindow {
			return ArbitrationDecision{Winner: b, Outcome: ArbitrationSingleObserved, Reason: "newer_sample_within_window"}
		}
	}

	if !a.Comparable || !b.Comparable {
		if collectorPriority(b) > collectorPriority(a) {
			return ArbitrationDecision{Winner: b, Outcome: ArbitrationConflict, Reason: "incomparable_evidence"}
		}
		return ArbitrationDecision{Winner: a, Outcome: ArbitrationConflict, Reason: "incomparable_evidence"}
	}

	pa, pb := collectorPriority(a), collectorPriority(b)
	if a.PathType == b.PathType {
		if pb > pa {
			return ArbitrationDecision{Winner: b, Outcome: ArbitrationDualCorroborated, Reason: "corroborated_match"}
		}
		return ArbitrationDecision{Winner: a, Outcome: ArbitrationDualCorroborated, Reason: "corroborated_match"}
	}

	// Contradictory fresh samples: retain priority winner while explicitly marking conflict.
	if pb > pa {
		return ArbitrationDecision{Winner: b, Outcome: ArbitrationConflict, Reason: "contradictory_fresh_samples"}
	}
	return ArbitrationDecision{Winner: a, Outcome: ArbitrationConflict, Reason: "contradictory_fresh_samples"}
}

// EventType enumerates the frozen 15 canonical telemetry event types (PROTOCOL.md §5.2).
type EventType string

const (
	EventPathSelected     EventType = "path.selected"
	EventPathChanged      EventType = "path.changed"
	EventPathDegraded     EventType = "path.degraded"
	EventPathRecovered    EventType = "path.recovered"
	EventEndpointChanged  EventType = "endpoint.changed"
	EventDiscoveryStarted EventType = "discovery.started"
	EventDiscoveryResult  EventType = "discovery.result"
	EventDERPConnected    EventType = "derp.connected"
	EventDERPDisconnected EventType = "derp.disconnected"
	EventNetworkChanged   EventType = "network.changed"
	EventProxyChanged     EventType = "proxy.changed"
	EventInstanceReloaded EventType = "instance.reloaded"
	EventProbeCompleted   EventType = "probe.completed"
	EventAgentOffline     EventType = "agent.offline"
	EventTelemetryDropped EventType = "telemetry.dropped"
)

var validEventTypes = map[EventType]struct{}{
	EventPathSelected:     {},
	EventPathChanged:      {},
	EventPathDegraded:     {},
	EventPathRecovered:    {},
	EventEndpointChanged:  {},
	EventDiscoveryStarted: {},
	EventDiscoveryResult:  {},
	EventDERPConnected:    {},
	EventDERPDisconnected: {},
	EventNetworkChanged:   {},
	EventProxyChanged:     {},
	EventInstanceReloaded: {},
	EventProbeCompleted:   {},
	EventAgentOffline:     {},
	EventTelemetryDropped: {},
}

// AllEventTypes returns the 15 frozen canonical EventTypes in stable order.
func AllEventTypes() []EventType {
	return []EventType{
		EventPathSelected,
		EventPathChanged,
		EventPathDegraded,
		EventPathRecovered,
		EventEndpointChanged,
		EventDiscoveryStarted,
		EventDiscoveryResult,
		EventDERPConnected,
		EventDERPDisconnected,
		EventNetworkChanged,
		EventProxyChanged,
		EventInstanceReloaded,
		EventProbeCompleted,
		EventAgentOffline,
		EventTelemetryDropped,
	}
}

// IsValid reports whether e is one of the 15 frozen canonical event types.
func (e EventType) IsValid() bool {
	_, ok := validEventTypes[e]
	return ok
}

// Capabilities declares non-blocking read-only observation and active probing
// capabilities supported by a specific agent build/mode (PROTOCOL.md §3).
type Capabilities struct {
	CanReadPathKind        bool `json:"can_read_path_kind"`
	CanReadEndpoint        bool `json:"can_read_endpoint"`
	CanReadDERPRegion      bool `json:"can_read_derp_region"`
	CanReadPeerTraffic     bool `json:"can_read_peer_traffic"`
	CanReadUnderlay        bool `json:"can_read_underlay"`
	CanReadOverlay         bool `json:"can_read_overlay"`
	CanRunActiveRTTProbe   bool `json:"can_run_active_rtt_probe"`
	CanProbeCustomDERP     bool `json:"can_probe_custom_derp"`
	CanProbeNATTraversal   bool `json:"can_probe_nat_traversal"`
	SupportsDiskSpool      bool `json:"supports_disk_spool"`
	SupportsInboundForward bool `json:"supports_inbound_forward"`
}

// DefaultCapabilitiesForMode returns baseline honest capabilities for mode.
func DefaultCapabilitiesForMode(mode AgentMode) Capabilities {
	switch mode {
	case AgentModeFull:
		return Capabilities{
			CanReadPathKind:      true,
			CanReadEndpoint:      true,
			CanReadDERPRegion:    true,
			CanReadPeerTraffic:   true,
			CanReadUnderlay:      true,
			CanReadOverlay:       true,
			CanRunActiveRTTProbe: true,
			CanProbeCustomDERP:   true,
			CanProbeNATTraversal: true,
			SupportsDiskSpool:    true,
		}
	case AgentModeEmbedded:
		return Capabilities{
			CanReadPathKind:        true,
			CanReadEndpoint:        true,
			CanReadDERPRegion:      true,
			CanReadPeerTraffic:     true,
			CanReadUnderlay:        true,
			CanReadOverlay:         true,
			CanRunActiveRTTProbe:   true,
			SupportsDiskSpool:      true,
			SupportsInboundForward: true,
		}
	case AgentModeLite:
		return Capabilities{
			CanReadPathKind:      true,
			CanReadEndpoint:      true,
			CanReadDERPRegion:    true,
			CanReadPeerTraffic:   true,
			CanRunActiveRTTProbe: true,
			CanProbeCustomDERP:   true,
			SupportsDiskSpool:    true,
		}
	default:
		return Capabilities{}
	}
}

// TailnetBinding defines the single-Tailnet identity binding contract (PRD D08, T48).
type TailnetBinding struct {
	ControlURL  string `json:"control_url"`
	TailnetID   string `json:"tailnet_id"`
	NodeID      string `json:"node_id"`
	NodeKey     string `json:"node_key,omitempty"`
	TailnetIPv4 string `json:"tailnet_ipv4,omitempty"`
	TailnetIPv6 string `json:"tailnet_ipv6,omitempty"`
}

// Validate enforces URL syntax and rejects non-Tailnet/FakeIP addresses.
func (b TailnetBinding) Validate() error {
	ctrl := strings.TrimSpace(b.ControlURL)
	if ctrl == "" {
		return fmt.Errorf("%w: control_url is required", ErrInvalidTailnetBinding)
	}
	u, err := url.Parse(ctrl)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("%w: invalid control_url %q", ErrInvalidTailnetBinding, RedactSecrets(ctrl))
	}
	if strings.TrimSpace(b.TailnetID) == "" {
		return fmt.Errorf("%w: tailnet_id is required", ErrInvalidTailnetBinding)
	}
	if strings.TrimSpace(b.NodeID) == "" {
		return fmt.Errorf("%w: node_id is required", ErrInvalidTailnetBinding)
	}
	if raw4 := strings.TrimSpace(b.TailnetIPv4); raw4 != "" {
		addr, err := ParseTailnetIP(raw4)
		if err != nil || !addr.Is4() {
			return fmt.Errorf("%w: invalid tailnet_ipv4 %q: %w", ErrInvalidTailnetBinding, raw4, err)
		}
	}
	if raw6 := strings.TrimSpace(b.TailnetIPv6); raw6 != "" {
		addr, err := ParseTailnetIP(raw6)
		if err != nil || !addr.Is6() {
			return fmt.Errorf("%w: invalid tailnet_ipv6 %q: %w", ErrInvalidTailnetBinding, raw6, err)
		}
	}
	return nil
}

// BindingKey returns the canonical single-tailnet identifier derived from ControlURL + TailnetID.
func (b TailnetBinding) BindingKey() string {
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(b.ControlURL), "/")) + "|" + strings.TrimSpace(b.TailnetID)
}

// NamespaceBinding captures the four-part cross-target isolation namespace
// (PROTOCOL.md §4: server_node_id, tailnet_id, local_node_id, instance_id).
type NamespaceBinding struct {
	ServerNodeID string        `json:"server_node_id"`
	TailnetID    string        `json:"tailnet_id"`
	LocalNodeID  string        `json:"local_node_id"`
	InstanceID   string        `json:"instance_id"`
	ServerURL    string        `json:"server_url,omitempty"`
	Channel      TransportMode `json:"channel,omitempty"`
}

// Validate ensures no target namespace component is empty.
func (n NamespaceBinding) Validate() error {
	if strings.TrimSpace(n.ServerNodeID) == "" ||
		strings.TrimSpace(n.TailnetID) == "" ||
		strings.TrimSpace(n.LocalNodeID) == "" ||
		strings.TrimSpace(n.InstanceID) == "" {
		return fmt.Errorf("%w: server_node_id, tailnet_id, local_node_id, and instance_id are required", ErrInvalidTailnetBinding)
	}
	return nil
}

// Key returns a deterministic collision-free SHA-256 hex key over the namespace fields.
func (n NamespaceBinding) Key() string {
	parts := []string{
		strings.TrimSpace(n.ServerNodeID),
		strings.TrimSpace(n.TailnetID),
		strings.TrimSpace(n.LocalNodeID),
		strings.TrimSpace(n.InstanceID),
		strings.ToLower(strings.TrimRight(strings.TrimSpace(n.ServerURL), "/")),
		string(n.Channel),
	}
	var buf []byte
	for _, p := range parts {
		buf = append(buf, fmt.Sprintf("%d:%s|", len(p), p)...)
	}
	sum := sha256.Sum256(buf)
	return hex.EncodeToString(sum[:])
}

// IdempotencyKey implements PROTOCOL.md §1 (agent_id, instance_id / session_id, sequence).
type IdempotencyKey struct {
	AgentID    string `json:"agent_id"`
	InstanceID string `json:"instance_id"`
	SessionID  string `json:"session_id"`
	Sequence   uint64 `json:"sequence"`
}

// Validate checks that idempotency tuple fields are populated.
func (k IdempotencyKey) Validate() error {
	if strings.TrimSpace(k.AgentID) == "" ||
		strings.TrimSpace(k.InstanceID) == "" ||
		strings.TrimSpace(k.SessionID) == "" ||
		k.Sequence == 0 {
		return fmt.Errorf("%w: agent_id, instance_id, session_id, and non-zero sequence are required", ErrInvalidIdempotencyKey)
	}
	return nil
}

// String renders the canonical idempotency key string.
func (k IdempotencyKey) String() string {
	return fmt.Sprintf("%s/%s/%s/%d", k.AgentID, k.InstanceID, k.SessionID, k.Sequence)
}

// IdempotencyOutcome represents server-side deduplication checks (PROTOCOL.md §1, §6.2).
type IdempotencyOutcome string

const (
	IdempotencyOutcomeNew       IdempotencyOutcome = "new"
	IdempotencyOutcomeDuplicate IdempotencyOutcome = "duplicate"
	IdempotencyOutcomeConflict  IdempotencyOutcome = "conflict"
)

// CheckIdempotency compares previously persisted payload hash against incoming payload hash.
func CheckIdempotency(existingPayloadHash, incomingPayloadHash string) IdempotencyOutcome {
	if existingPayloadHash == "" {
		return IdempotencyOutcomeNew
	}
	if existingPayloadHash == incomingPayloadHash {
		return IdempotencyOutcomeDuplicate
	}
	return IdempotencyOutcomeConflict
}

// CounterDedupKey implements PROTOCOL.md §3 deduplication tuple:
// (counter_source_id, boot_generation, peer_id, direction, path_type, layer).
type CounterDedupKey struct {
	CounterSourceID string   `json:"counter_source_id"`
	BootGeneration  uint64   `json:"boot_generation"`
	PeerID          string   `json:"peer_id"`
	Direction       string   `json:"direction"` // "tx" | "rx"
	PathType        PathType `json:"path_type"`
	Layer           string   `json:"layer"` // "overlay" | "underlay" | "magicsock"
}

// Validate verifies required components of CounterDedupKey.
func (k CounterDedupKey) Validate() error {
	if strings.TrimSpace(k.CounterSourceID) == "" || strings.TrimSpace(k.PeerID) == "" {
		return fmt.Errorf("%w: counter_source_id and peer_id are required", ErrInvalidCounterDedupKey)
	}
	if k.Direction != "tx" && k.Direction != "rx" {
		return fmt.Errorf("%w: direction must be \"tx\" or \"rx\"", ErrInvalidCounterDedupKey)
	}
	if !k.PathType.IsValid() {
		return fmt.Errorf("%w: invalid path_type %q", ErrInvalidCounterDedupKey, k.PathType)
	}
	if strings.TrimSpace(k.Layer) == "" {
		return fmt.Errorf("%w: layer is required", ErrInvalidCounterDedupKey)
	}
	return nil
}

// String renders the canonical deduplication key string.
func (k CounterDedupKey) String() string {
	return fmt.Sprintf("%s|%d|%s|%s|%s|%s",
		k.CounterSourceID, k.BootGeneration, k.PeerID, k.Direction, k.PathType, k.Layer)
}

// CounterDelta stores strictly non-negative traffic delta values with reset tracking.
type CounterDelta struct {
	DeltaTxBytes   uint64 `json:"delta_tx_bytes"`
	DeltaRxBytes   uint64 `json:"delta_rx_bytes"`
	DeltaTxPackets uint64 `json:"delta_tx_packets"`
	DeltaRxPackets uint64 `json:"delta_rx_packets"`
	ResetDetected  bool   `json:"reset_detected"`
}

// ComputeCounterDelta safely calculates byte/packet deltas without uint64 underflow
// across collector restarts or counter resets (T78).
func ComputeCounterDelta(prevObserved bool, prevTxB, prevRxB, prevTxP, prevRxP, curTxB, curRxB, curTxP, curRxP uint64) CounterDelta {
	if !prevObserved || curTxB < prevTxB || curRxB < prevRxB || curTxP < prevTxP || curRxP < prevRxP {
		return CounterDelta{
			DeltaTxBytes:   curTxB,
			DeltaRxBytes:   curRxB,
			DeltaTxPackets: curTxP,
			DeltaRxPackets: curRxP,
			ResetDetected:  prevObserved,
		}
	}
	return CounterDelta{
		DeltaTxBytes:   curTxB - prevTxB,
		DeltaRxBytes:   curRxB - prevRxB,
		DeltaTxPackets: curTxP - prevTxP,
		DeltaRxPackets: curRxP - prevRxP,
		ResetDetected:  false,
	}
}

// PathTransition captures overlay path state transitions for an event (PROTOCOL.md §1).
type PathTransition struct {
	Previous      PathType `json:"previous"`
	Current       PathType `json:"current"`
	PreviousRelay string   `json:"previous_relay,omitempty"`
	CurrentRelay  string   `json:"current_relay,omitempty"`
	DERPRegionID  int      `json:"derp_region_id,omitempty"`
}

// TrafficDelta captures per-event packet/byte counter increments.
type TrafficDelta struct {
	DedupKey     CounterDedupKey `json:"dedup_key"`
	Delta        CounterDelta    `json:"delta"`
	Direction    string          `json:"direction,omitempty"`
	Endpoint     string          `json:"endpoint,omitempty"`
	DERPRegionID int             `json:"derp_region_id,omitempty"`
}

// RTTProbeSample records active or passive RTT measurements. RTTMs MUST stay nil
// when unknown or unmeasured (PRD T11, T37).
type RTTProbeSample struct {
	PeerNodeID        string            `json:"peer_node_id"`
	TargetAddr        string            `json:"target_addr"`
	PathType          PathType          `json:"path_type"`
	DERPRegionID      int               `json:"derp_region_id,omitempty"`
	Reachability      ReachabilityState `json:"reachability"`
	RTTMs             *float64          `json:"rtt_ms"` // nil when unmeasured/timed out
	LossRatio         *float64          `json:"loss_ratio,omitempty"`
	MeasuredAt        time.Time         `json:"measured_at"`
	MonotonicOffsetNS int64             `json:"monotonic_offset_ns"`
	ProbeMode         ProbeMode         `json:"probe_mode"`
	ErrorRedacted     string            `json:"error_redacted,omitempty"`
}

// Sanitize strips secrets and bounds free-text error lengths.
func (s *RTTProbeSample) Sanitize() {
	if s == nil {
		return
	}
	s.ErrorRedacted = clampAndRedact(s.ErrorRedacted)
}

// NodePresence describes the local Tailscale view at sample time. A short
// display label is never an identity. Nil Online means no control-plane
// observation, and a missing expiry does not establish a non-expiring key.
type NodePresence struct {
	MachineName string    `json:"machine_name,omitempty"`
	Online      *bool     `json:"online,omitempty"`
	KeyExpired  bool      `json:"key_expired,omitempty"`
	KeyExpiry   time.Time `json:"key_expiry,omitzero"`
}

var machineLabel = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

// ValidMachineName accepts a single, non-sensitive DNS label.
func ValidMachineName(name string) bool {
	if !machineLabel.MatchString(name) {
		return false
	}
	lower := strings.ToLower(name)
	return RedactSecrets(lower) == lower
}

// IsValid restricts names and timestamps both before encoding and on receipt.
func (p NodePresence) IsValid() bool {
	_, offset := p.KeyExpiry.Zone()
	return (p.MachineName == "" || ValidMachineName(p.MachineName)) && offset == 0 &&
		(p.KeyExpiry.IsZero() || p.KeyExpiry.Year() > 1 && p.KeyExpiry.Year() <= 9999)
}

// PeerLinkSample summarizes current link status and traffic delta for a single peer.
type PeerLinkSample struct {
	PeerNodeID        string           `json:"peer_node_id"`
	Presence          NodePresence     `json:"presence,omitzero"`
	PeerDNSName       string           `json:"peer_dns_name,omitempty"`
	PeerTailnetIPs    []string         `json:"peer_tailnet_ips,omitempty"`
	PathType          PathType         `json:"path_type"`
	Activity          ActivityState    `json:"activity"`
	ActiveEndpoint    string           `json:"active_endpoint,omitempty"`
	DERPRegionID      int              `json:"derp_region_id,omitempty"`
	RTTMs             *float64         `json:"rtt_ms"`
	TxBytesDelta      uint64           `json:"tx_bytes_delta"`
	RxBytesDelta      uint64           `json:"rx_bytes_delta"`
	TxPacketsDelta    uint64           `json:"tx_packets_delta"`
	RxPacketsDelta    uint64           `json:"rx_packets_delta"`
	DedupKey          CounterDedupKey  `json:"dedup_key"`
	Source            EvidenceSource   `json:"source"`
	Confidence        CausalConfidence `json:"confidence"`
	Observed          bool             `json:"observed"`
	LastSeenAt        time.Time        `json:"last_seen_at"`
	MonotonicOffsetNS int64            `json:"monotonic_offset_ns"`
}

// UnderlayRecord tracks an explicit underlay dial event from SystemDial or MagicSock hooks.
type UnderlayRecord struct {
	DialID            string           `json:"dial_id"`
	TargetAddr        string           `json:"target_addr"`
	ResolvedIP        string           `json:"resolved_ip,omitempty"`
	Network           string           `json:"network"`
	DurationMs        *float64         `json:"duration_ms"`
	Succeeded         bool             `json:"succeeded"`
	ProxyBypassed     bool             `json:"proxy_bypassed"`
	Cause             ArbitrationCause `json:"cause"`
	ErrorRedacted     string           `json:"error_redacted,omitempty"`
	ObservedAt        time.Time        `json:"observed_at"`
	MonotonicOffsetNS int64            `json:"monotonic_offset_ns"`
}

// Sanitize strips secrets from error text.
func (r *UnderlayRecord) Sanitize() {
	if r == nil {
		return
	}
	r.ErrorRedacted = clampAndRedact(r.ErrorRedacted)
}

// UnderlaySnapshot summarizes bounded recent underlay dial outcomes.
type UnderlaySnapshot struct {
	SampledAt   time.Time        `json:"sampled_at"`
	TotalDials  uint64           `json:"total_dials"`
	FailedDials uint64           `json:"failed_dials"`
	Records     []UnderlayRecord `json:"records,omitempty"`
}

// Sanitize strips secrets across underlay records.
func (u *UnderlaySnapshot) Sanitize() {
	if u == nil {
		return
	}
	for i := range u.Records {
		u.Records[i].Sanitize()
	}
}

// DiagnosticFinding represents one redacted diagnostic item inside DiagnosticSnapshot.
type DiagnosticFinding struct {
	Code     string   `json:"code"`
	Severity Severity `json:"severity"`
	Summary  string   `json:"summary"`
	Detail   string   `json:"detail,omitempty"`
}

// Sanitize scrubs secrets and enforces field length limits.
func (f *DiagnosticFinding) Sanitize() {
	if f == nil {
		return
	}
	f.Summary = clampAndRedact(f.Summary)
	f.Detail = clampAndRedact(f.Detail)
}

// DiagnosticSnapshot captures node diagnostics without conflating collector reachability
// with VPN health (PRD T67).
type DiagnosticSnapshot struct {
	SnapshotID         string              `json:"snapshot_id"`
	BootID             string              `json:"boot_id"`
	NodeID             string              `json:"node_id"`
	CapturedAt         time.Time           `json:"captured_at"`
	MonotonicOffsetNS  int64               `json:"monotonic_offset_ns"`
	Reporting          ReportingState      `json:"reporting"`
	Lifecycle          LifecycleState      `json:"lifecycle"` // explicitly separate from Reporting (T67)
	TransportMode      TransportMode       `json:"transport_mode"`
	Capabilities       Capabilities        `json:"capabilities"`
	OfflineCacheStatus OfflineCacheStatus  `json:"offline_cache_status"`
	ClockOffsetKnown   bool                `json:"clock_offset_known"`
	ClockOffsetMs      *float64            `json:"clock_offset_ms,omitempty"`
	TimeQualityWarning bool                `json:"time_quality_warning"`
	Findings           []DiagnosticFinding `json:"findings,omitempty"`
}

// Sanitize scrubs all findings inside DiagnosticSnapshot.
func (d *DiagnosticSnapshot) Sanitize() {
	if d == nil {
		return
	}
	for i := range d.Findings {
		d.Findings[i].Sanitize()
	}
}

// NodeSnapshot captures a node's point-in-time capabilities, peer link state, and diagnostics.
type NodeSnapshot struct {
	Binding   TailnetBinding `json:"binding"`
	Presence  NodePresence   `json:"presence,omitzero"`
	Hostname  string         `json:"hostname"`
	OS        string         `json:"os"`
	AgentMode AgentMode      `json:"agent_mode"`
	Core      *CoreSnapshot  `json:"core,omitempty"`
	// CoreRef is an optional, private-only Linux Lite reference to a local
	// Full daemon. It conveys no counters or additional write permission.
	CoreRef          string              `json:"core_ref,omitempty"`
	AgentVersion     string              `json:"agent_version"`
	UpstreamCommit   string              `json:"upstream_commit"`
	ProbeMode        ProbeMode           `json:"probe_mode"`
	Capabilities     Capabilities        `json:"capabilities"`
	Lifecycle        LifecycleState      `json:"lifecycle"`
	Reporting        ReportingState      `json:"reporting"`
	Peers            []PeerLinkSample    `json:"peers,omitempty"`
	Underlay         *UnderlaySnapshot   `json:"underlay,omitempty"`
	LatestDiagnostic *DiagnosticSnapshot `json:"latest_diagnostic,omitempty"`
}

// Sanitize scrubs nested snapshots.
func (n *NodeSnapshot) Sanitize() {
	if n == nil {
		return
	}
	n.Underlay.Sanitize()
	n.LatestDiagnostic.Sanitize()
}

// Event represents the canonical PROTOCOL.md §1 v1 telemetry event envelope.
type Event struct {
	SchemaVersion     int                 `json:"schema_version"`
	TailnetID         string              `json:"tailnet_id"`
	AgentID           string              `json:"agent_id,omitempty"`
	InstanceID        string              `json:"instance_id"`
	SessionID         string              `json:"session_id"`
	Sequence          uint64              `json:"sequence"`
	ObservedAt        time.Time           `json:"observed_at"`
	SentAt            time.Time           `json:"sent_at,omitempty"`
	MonotonicOffsetNS int64               `json:"monotonic_offset_ns"`
	CounterSourceID   string              `json:"counter_source_id,omitempty"`
	SourceNodeID      string              `json:"source_node_id"`
	TargetNodeID      string              `json:"target_node_id,omitempty"`
	Event             EventType           `json:"event"`
	Severity          Severity            `json:"severity"`
	Source            EvidenceSource      `json:"source"`
	Confidence        CausalConfidence    `json:"confidence"`
	Path              *PathTransition     `json:"path,omitempty"`
	Activity          ActivityState       `json:"activity,omitempty"`
	RTTMs             *float64            `json:"rtt_ms,omitempty"`
	ReasonCode        string              `json:"reason_code,omitempty"`
	Traffic           *TrafficDelta       `json:"traffic,omitempty"`
	ArbitrationCause  ArbitrationCause    `json:"arbitration_cause,omitempty"`
	Underlay          *UnderlayRecord     `json:"underlay,omitempty"`
	Diagnostic        *DiagnosticSnapshot `json:"diagnostic,omitempty"`
	Message           string              `json:"message,omitempty"`
	Attributes        map[string]string   `json:"attributes,omitempty"`
}

// Sanitize scrubs secrets and enforces length bounds on string fields.
func (e *Event) Sanitize() {
	if e == nil {
		return
	}
	e.Message = clampAndRedact(e.Message)
	e.ReasonCode = clampAndRedact(e.ReasonCode)
	e.Underlay.Sanitize()
	e.Diagnostic.Sanitize()
	if len(e.Attributes) > 0 {
		clean := make(map[string]string, len(e.Attributes))
		for k, v := range e.Attributes {
			cleanKey := clampAndRedact(k)
			clean[cleanKey] = clampAndRedact(v)
		}
		e.Attributes = clean
	}
}

// Validate checks schema version, canonical enums, non-negative monotonic offsets,
// and field size limits.
func (e *Event) Validate() error {
	if e.SchemaVersion == 0 {
		e.SchemaVersion = CurrentSchemaVersion
	}
	if _, err := NegotiateSchemaVersion(e.SchemaVersion); err != nil {
		return err
	}
	if strings.TrimSpace(e.TailnetID) == "" || strings.TrimSpace(e.InstanceID) == "" || strings.TrimSpace(e.SessionID) == "" {
		return fmt.Errorf("%w: tailnet_id, instance_id, and session_id are required", ErrInvalidEvent)
	}
	if e.Sequence == 0 {
		return fmt.Errorf("%w: sequence must be >= 1", ErrInvalidEvent)
	}
	if e.ObservedAt.IsZero() {
		return fmt.Errorf("%w: observed_at is required", ErrInvalidEvent)
	}
	if e.MonotonicOffsetNS < 0 {
		return fmt.Errorf("%w: monotonic_offset_ns cannot be negative", ErrInvalidEvent)
	}
	if !e.Event.IsValid() {
		return fmt.Errorf("%w: unknown event type %q", ErrInvalidEvent, e.Event)
	}
	if e.Severity != "" && !e.Severity.IsValid() {
		return fmt.Errorf("%w: unknown severity %q", ErrInvalidEvent, e.Severity)
	}
	if e.Source != "" && !e.Source.IsValid() {
		return fmt.Errorf("%w: unknown evidence source %q", ErrInvalidEvent, e.Source)
	}
	if e.Activity != "" && !e.Activity.IsValid() {
		return fmt.Errorf("%w: unknown activity %q", ErrInvalidEvent, e.Activity)
	}
	if e.Path != nil {
		if !e.Path.Previous.ValidRelayName(e.Path.PreviousRelay) || !e.Path.Current.ValidRelayName(e.Path.CurrentRelay) {
			return fmt.Errorf("%w: invalid relay name", ErrInvalidEvent)
		}
		if !e.Path.Current.IsValid() || (e.Path.Previous != "" && !e.Path.Previous.IsValid()) {
			return fmt.Errorf("%w: invalid path transition enum", ErrInvalidEvent)
		}
	}
	if e.ArbitrationCause != "" && !e.ArbitrationCause.IsValid() {
		return fmt.Errorf("%w: invalid arbitration_cause %q", ErrInvalidEvent, e.ArbitrationCause)
	}
	if e.Traffic != nil {
		if err := e.Traffic.DedupKey.Validate(); err != nil {
			return err
		}
	}
	if e.Diagnostic != nil && len(e.Diagnostic.Findings) > MaxDiagnosticFindings {
		return fmt.Errorf("%w: diagnostic findings %d exceed %d", ErrInvalidEvent, len(e.Diagnostic.Findings), MaxDiagnosticFindings)
	}
	if len(e.Message) > MaxFieldLength || len(e.ReasonCode) > MaxFieldLength {
		return ErrFieldTooLong
	}
	return nil
}

// TelemetryBatch wraps one idempotent upload unit with NodeSnapshot, bounded Events,
// target namespace tag, and optional T77 clock exchange probe timestamps.
type TelemetryBatch struct {
	SchemaVersion      int                `json:"schema_version"`
	BatchID            string             `json:"batch_id"`
	IdempotencyKey     IdempotencyKey     `json:"idempotency_key"`
	TargetNamespaceKey string             `json:"target_namespace_key"`
	BootID             string             `json:"boot_id"`
	Epoch              uint64             `json:"epoch"`
	SentAt             time.Time          `json:"sent_at"`
	ClockExchange      *ClockExchangeWire `json:"clock_exchange,omitempty"`
	Node               NodeSnapshot       `json:"node"`
	Events             []Event            `json:"events"`
	PayloadSHA256      string             `json:"payload_sha256,omitempty"`
}

// Sanitize recursively scrubs secrets from all nested structures inside the batch.
func (b *TelemetryBatch) Sanitize() {
	if b == nil {
		return
	}
	b.Node.Sanitize()
	for i := range b.Events {
		b.Events[i].Sanitize()
	}
}

// Validate enforces schema negotiation, hard event/finding caps, Tailnet binding,
// and idempotency invariants before encoding or ingesting a batch.
func (b *TelemetryBatch) Validate() error {
	if b == nil {
		return fmt.Errorf("%w: nil batch", ErrInvalidBatchPayload)
	}
	if _, err := NegotiateSchemaVersion(b.SchemaVersion); err != nil {
		return err
	}
	if strings.TrimSpace(b.BatchID) == "" {
		return fmt.Errorf("%w: batch_id is required", ErrInvalidBatchPayload)
	}
	if err := b.IdempotencyKey.Validate(); err != nil {
		return err
	}
	if err := b.Node.Binding.Validate(); err != nil {
		return err
	}
	if !b.Node.Presence.IsValid() {
		return fmt.Errorf("%w: invalid node presence", ErrInvalidBatchPayload)
	}
	if b.Node.Core != nil {
		for _, sample := range b.Node.Core.Peers {
			if !sample.Selected.ValidRelayName(sample.RelayName) {
				return fmt.Errorf("%w: invalid relay name", ErrInvalidBatchPayload)
			}
		}
	}
	for i := range b.Node.Peers {
		if !b.Node.Peers[i].Presence.IsValid() {
			return fmt.Errorf("%w: invalid peer presence", ErrInvalidBatchPayload)
		}
	}
	if len(b.Events) > MaxBatchEvents {
		return fmt.Errorf("%w: got %d, max %d", ErrBatchTooManyEvents, len(b.Events), MaxBatchEvents)
	}
	if b.Node.LatestDiagnostic != nil && len(b.Node.LatestDiagnostic.Findings) > MaxDiagnosticFindings {
		return fmt.Errorf("%w: node diagnostic findings %d exceed %d", ErrInvalidBatchPayload,
			len(b.Node.LatestDiagnostic.Findings), MaxDiagnosticFindings)
	}
	for i := range b.Events {
		if err := b.Events[i].Validate(); err != nil {
			return fmt.Errorf("event[%d]: %w", i, err)
		}
	}
	return nil
}

// ComputeContentDigest computes a deterministic SHA-256 hex digest of the batch
// body for idempotency conflict verification. Per-attempt transport fields
// (PayloadSHA256, SentAt, ClockExchange) are excluded so that retries of the
// same idempotent batch keep a stable digest.
func (b *TelemetryBatch) ComputeContentDigest() (string, error) {
	if b == nil {
		return "", ErrInvalidBatchPayload
	}
	copyBatch := *b
	copyBatch.PayloadSHA256 = ""
	copyBatch.SentAt = time.Time{}
	copyBatch.ClockExchange = nil
	raw, err := json.Marshal(copyBatch)
	if err != nil {
		return "", fmt.Errorf("marshal batch for digest: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// EncodeBatchJSON sanitizes, validates, encodes to JSON, and enforces MaxUncompressedBatchBytes.
func EncodeBatchJSON(b *TelemetryBatch) ([]byte, error) {
	if b == nil {
		return nil, fmt.Errorf("%w: nil batch", ErrInvalidBatchPayload)
	}
	b.Sanitize()
	if err := b.Validate(); err != nil {
		return nil, err
	}
	if b.PayloadSHA256 == "" {
		digest, err := b.ComputeContentDigest()
		if err != nil {
			return nil, err
		}
		b.PayloadSHA256 = digest
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, fmt.Errorf("encode batch json: %w", err)
	}
	if len(raw) > MaxUncompressedBatchBytes {
		return nil, fmt.Errorf("%w: encoded size %d exceeds %d", ErrPayloadTooLarge, len(raw), MaxUncompressedBatchBytes)
	}
	return raw, nil
}

// DecodeBatchJSON safely reads at most MaxUncompressedBatchBytes+1 bytes (preventing
// zip-bomb memory expansion), unmarshals strictly, and validates schema & limits.
func DecodeBatchJSON(r io.Reader) (*TelemetryBatch, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: nil reader", ErrInvalidBatchPayload)
	}
	limited := io.LimitReader(r, MaxUncompressedBatchBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("read telemetry payload: %w", err)
	}
	if len(raw) > MaxUncompressedBatchBytes {
		return nil, fmt.Errorf("%w: payload exceeds %d bytes", ErrPayloadTooLarge, MaxUncompressedBatchBytes)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, fmt.Errorf("%w: empty payload", ErrInvalidBatchPayload)
	}

	var batch TelemetryBatch
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&batch); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidBatchPayload, err)
	}
	var trailing json.RawMessage
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: unexpected trailing data after batch object", ErrInvalidBatchPayload)
	}
	if err := batch.Validate(); err != nil {
		return nil, err
	}
	batch.Sanitize()
	return &batch, nil
}

// BatchAck represents Server persistence confirmation returned on HTTP 200/202 (PROTOCOL.md §6.2).
type BatchAck struct {
	// ServerVersion is optional metadata from the verified response header.
	// A JSON body or a public fallback cannot supply it.
	ServerVersion    string             `json:"-"`
	RelaysV1         bool               `json:"-"`
	PassiveV1        bool               `json:"passive_v1,omitempty"`
	ReportSeconds    int                `json:"report_seconds,omitempty"`
	SchemaVersion    int                `json:"schema_version"`
	BatchID          string             `json:"batch_id"`
	IdempotencyKey   IdempotencyKey     `json:"idempotency_key"`
	AcceptedCount    int                `json:"accepted_count"`
	DuplicateCount   int                `json:"duplicate_count"`
	ConflictCount    int                `json:"conflict_count"`
	QuarantinedCount int                `json:"quarantined_count"`
	AckedThroughSeq  uint64             `json:"acked_through_seq"`
	ServerTime       *time.Time         `json:"server_time,omitempty"`
	ClockExchange    *ClockExchangeWire `json:"clock_exchange,omitempty"`
}

// ControlPlaneNode represents read-only node metadata returned by ControlPlaneProvider
// (ARCHITECTURE.md §5).
type ControlPlaneNode struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Addresses []string `json:"addresses"`
	Online    bool     `json:"online"`
	ClientVer string   `json:"client_version,omitempty"`
	OS        string   `json:"os,omitempty"`
	Tags      []string `json:"tags,omitempty"`
}

// DERPMapSnapshot captures an immutable point-in-time view of DERP regions (ARCHITECTURE.md §5).
type DERPMapSnapshot struct {
	CapturedAt time.Time      `json:"captured_at"`
	ETag       string         `json:"etag,omitempty"`
	Regions    map[int]string `json:"regions,omitempty"`
	RawHuJSON  string         `json:"raw_hujson,omitempty"`
}

func clampAndRedact(s string) string {
	if s == "" {
		return ""
	}
	redacted := RedactSecrets(s)
	if len(redacted) <= MaxFieldLength {
		return redacted
	}
	// Preserve valid UTF-8 boundary when clamping.
	cutoff := MaxFieldLength
	for cutoff > 0 && (redacted[cutoff]&0xC0) == 0x80 {
		cutoff--
	}
	return redacted[:cutoff]
}
