package ingest

import (
	"regexp"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// These identify the fixed build and the bounded writer profiles. No
// endpoint addresses or VPN controls can be included.
const (
	FullRevision         = "495fc46e0376ace00c2c941cafd9d43a7be01e73"
	WindowsFullRevision  = "bd219a1824803eebe7d61aa7454d94c684f2d22d"
	FullVersion          = "full-1"
	LinuxFullVersion     = "full-linux-2"
	LinuxFullRevision    = WindowsFullRevision
	WindowsFullVersion   = "full-windows-1"
	AndroidLegacyVersion = "full-android-1"
	AndroidFullVersion   = "full-android-2"
	AndroidFullRevision  = WindowsFullRevision
	EmbeddedRevision     = "ff0ecd81818198276db45f60d6912b4ef518fac4"
	EmbeddedVersion      = "embedded-1"
	MaxCorePeers         = 512
	MaxCoreChanges       = protocol.MaxAgentEventsPerSec
	MaxCoreEventAge      = time.Minute
)

var coreSource = regexp.MustCompile("^mc-[0-9a-f]{32}$")
var fullInstance = regexp.MustCompile("^fi-[0-9a-f]{32}$")
var embeddedInstance = regexp.MustCompile("^ei-[0-9a-f]{32}$")

func FullCapabilities() protocol.Capabilities {
	return protocol.Capabilities{CanReadPathKind: true, CanReadPeerTraffic: true, CanReadOverlay: true, SupportsDiskSpool: true}
}

func EmbeddedCapabilities() protocol.Capabilities {
	c := FullCapabilities()
	c.CanReadUnderlay = true
	return c
}

func ValidCoreID(id string) bool { return coreSource.MatchString(id) }

func ValidCounter(c protocol.CorePeer) bool {
	if c.Generation == 0 || (!c.Selected.IsCorePath() && c.Selected != protocol.PathTypeUnknown) || len(c.Paths) != len(protocol.CorePaths()) || !c.Selected.ValidRelayName(c.RelayName) {
		return false
	}
	for _, path := range protocol.CorePaths() {
		if _, ok := c.Paths[path]; !ok {
			return false
		}
	}
	return true
}

func ValidFullSnapshot(n protocol.NodeSnapshot) bool {
	return n.AgentMode == protocol.AgentModeFull && validCoreSnapshot(n)
}

// All three systems retain old queued batches. Require the corresponding
// OS and writer profile as well when accepting a sample.
func FullRevisionFor(platform, revision string) bool {
	switch platform {
	case "windows", "android":
		return revision == WindowsFullRevision || revision == FullRevision
	case "linux":
		return revision == FullRevision || revision == LinuxFullRevision
	}
	return false
}

func validCoreSnapshot(n protocol.NodeSnapshot) bool {
	c := n.Core
	// Adaptive measurements require both a core writer and an explicit
	// capability. Validate every other passive field without modification.
	if n.ProbeMode == protocol.ProbeModeAdaptive {
		if !n.Capabilities.CanRunActiveRTTProbe {
			return false
		}
		n.Capabilities.CanRunActiveRTTProbe = false
		n.ProbeMode = protocol.ProbeModePassive
	}
	switch n.AgentMode {
	case protocol.AgentModeFull:
		linux := n.OS == "linux" && ((n.AgentVersion == FullVersion && n.UpstreamCommit == FullRevision) ||
			(n.AgentVersion == LinuxFullVersion && n.UpstreamCommit == LinuxFullRevision))
		windows := n.OS == "windows" && n.AgentVersion == WindowsFullVersion
		android := n.OS == "android" && ((n.AgentVersion == AndroidFullVersion && n.UpstreamCommit == AndroidFullRevision) ||
			(n.AgentVersion == AndroidLegacyVersion && n.UpstreamCommit == FullRevision))
		if (!linux && !windows && !android) || !FullRevisionFor(n.OS, n.UpstreamCommit) || n.Capabilities != FullCapabilities() {
			return false
		}
	case protocol.AgentModeEmbedded:
		if (n.OS != "linux" && n.OS != "android" && n.OS != "windows") || n.UpstreamCommit != EmbeddedRevision ||
			n.AgentVersion != EmbeddedVersion || n.Capabilities != EmbeddedCapabilities() || n.Underlay == nil ||
			n.Underlay.Records != nil || n.Underlay.SampledAt.IsZero() || n.Underlay.FailedDials > n.Underlay.TotalDials {
			return false
		}
		n.Underlay = nil
	default:
		return false
	}
	if n.CoreRef != "" || c == nil ||
		!ValidCoreID(c.SourceID) || c.Peers == nil || len(n.Peers) > MaxCorePeers || len(c.Peers) > len(n.Peers) ||
		!validPassive(n, true) {
		return false
	}
	// Only attach a counter to a peer in the filtered, current network map.
	matched := 0
	for _, p := range n.Peers {
		metric, ok := c.Peers[p.PeerNodeID]
		if ok {
			if metric.RelayName != "" && (n.AgentMode != protocol.AgentModeFull || !p.Observed || p.Activity != protocol.ActivityActive) {
				return false
			}
			if p.Presence.KeyExpired || !ValidCounter(metric) || metric.Passive != nil &&
				(n.AgentMode != protocol.AgentModeFull || !metric.Passive.Valid()) {
				return false
			}
			matched++
		}
		if p.Observed && (!ok || metric.Selected != p.PathType) {
			return false
		}
	}
	return matched == len(c.Peers)
}

func validFullBatch(b *protocol.TelemetryBatch, n protocol.NodeSnapshot) bool {
	d, k := b.Node.LatestDiagnostic, b.IdempotencyKey
	if d == nil || !validCoreSnapshot(n) || len(b.Events) > MaxCoreChanges ||
		k.Sequence == 0 || k.Sequence < uint64(len(b.Events)) {
		return false
	}
	for _, peer := range n.Core.Peers {
		if p := peer.Passive; p != nil && !p.EndsAt(d.MonotonicOffsetNS) {
			return false
		}
	}
	if n.AgentMode == protocol.AgentModeEmbedded {
		if !embeddedInstance.MatchString(k.InstanceID) || !n.Underlay.SampledAt.Equal(d.CapturedAt) {
			return false
		}
	} else if !fullInstance.MatchString(k.InstanceID) {
		return false
	}
	for _, p := range n.Peers {
		if p.Observed && (!p.LastSeenAt.Equal(d.CapturedAt) || p.Presence.KeyExpired) {
			return false
		}
	}
	var last time.Time
	var mono int64
	probes := 0
	for i, e := range b.Events {
		_, offset := e.ObservedAt.Zone()
		if e.SchemaVersion != protocol.CurrentSchemaVersion || e.AgentID != k.AgentID || e.InstanceID != k.InstanceID ||
			e.SessionID != k.SessionID || e.Sequence != k.Sequence-uint64(len(b.Events)-1-i) ||
			e.TailnetID != n.Binding.TailnetID || e.SourceNodeID != n.Binding.NodeID ||
			e.CounterSourceID != n.Core.SourceID || n.Core.Peers[e.TargetNodeID].Generation == 0 ||
			e.ObservedAt.IsZero() || offset != 0 || e.ObservedAt.Before(last) || e.ObservedAt.After(d.CapturedAt) ||
			d.CapturedAt.Sub(e.ObservedAt) >= MaxCoreEventAge || e.MonotonicOffsetNS < mono || e.MonotonicOffsetNS > d.MonotonicOffsetNS ||
			(time.Duration(d.MonotonicOffsetNS-e.MonotonicOffsetNS)-d.CapturedAt.Sub(e.ObservedAt)).Abs() > time.Second ||
			!e.SentAt.IsZero() || e.Traffic != nil || e.Diagnostic != nil || e.Underlay != nil ||
			e.Message != "" || e.Activity != "" || e.ArbitrationCause != "" {
			return false
		}
		last, mono = e.ObservedAt, e.MonotonicOffsetNS
		if e.Event == protocol.EventProbeCompleted {
			probes++
			if p, ok := ProbeResult(e); !ok || probes > ProbeHourlyLimit*ProbeAttempts ||
				(n.AgentMode == protocol.AgentModeFull && (p.Method != "icmp" || probes > 1)) ||
				(n.AgentMode == protocol.AgentModeEmbedded && p.Method != "disco") ||
				n.ProbeMode != protocol.ProbeModeAdaptive || !n.Capabilities.CanRunActiveRTTProbe {
				return false
			}
			continue
		}
		if !ValidSelectionEvent(e) || n.AgentMode != protocol.AgentModeFull && (e.Path.PreviousRelay != "" || e.Path.CurrentRelay != "") {
			return false
		}
	}
	return true
}

func validSelection(p protocol.PathType) bool { return p.IsCorePath() || p == protocol.PathTypeUnknown }

// ValidSelectionEvent checks the selection-specific evidence on both ingest
// and readback. Mixed traffic is possible but can never be a selected path.
// Callers separately bind the event to its source, frame and time range.
func ValidSelectionEvent(e protocol.Event) bool {
	if e.Path == nil || e.Path.DERPRegionID != 0 || e.Path.Previous == e.Path.Current ||
		!e.Path.Previous.ValidRelayName(e.Path.PreviousRelay) || !e.Path.Current.ValidRelayName(e.Path.CurrentRelay) ||
		!validSelection(e.Path.Previous) || !validSelection(e.Path.Current) ||
		e.Source != protocol.SourceObserved || e.Confidence != protocol.ConfidenceHigh ||
		e.Attributes != nil || e.RTTMs != nil || e.ReasonCode != "unknown" {
		return false
	}
	event, severity := protocol.SelectionChange(e.Path.Previous, e.Path.Current, e.Event == protocol.EventPathSelected)
	return e.Event == event && e.Severity == severity
}
