// Package ingest defines the Lite subset of v1 shared by the sender and receiver.
package ingest

import (
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

func ValidID(id string) bool {
	return idPattern.MatchString(id) && protocol.RedactSecrets(id) == id
}

func ValidHost(host string) bool {
	return protocol.ValidMachineName(host)
}

// Target returns only a private A or C server origin, never a fallback.
func Target(ns protocol.NamespaceBinding) *url.URL {
	u, err := url.Parse(ns.ServerURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Trim(u.EscapedPath(), "/") != "" ||
		!ValidID(ns.ServerNodeID) || !ValidID(ns.LocalNodeID) || !ValidID(ns.TailnetID) || !ValidID(ns.InstanceID) {
		return nil
	}
	if (u.Scheme == "http" && ns.Channel == protocol.TransportModeSchemeATailnetHTTP) ||
		(u.Scheme == "https" && ns.Channel == protocol.TransportModeSchemeCPublicDomainHTTPS) {
		return u
	}
	return nil
}

// ValidBatch applies the narrower Lite profile after v1 validation.
func ValidBatch(b *protocol.TelemetryBatch) bool {
	if b == nil || !ValidID(b.IdempotencyKey.AgentID) || !ValidID(b.IdempotencyKey.SessionID) ||
		!ValidID(b.BatchID) || (b.BootID != "" && !ValidID(b.BootID)) || len(b.Events) != 0 {
		return false
	}
	// Capture metadata is bound to its batch. Bare snapshots, including local
	// stdin imports, must still reject every diagnostic (ADR-0010).
	n := b.Node
	if d := n.LatestDiagnostic; d != nil {
		_, offset := d.CapturedAt.Zone()
		if b.BootID == "" || d.BootID != b.BootID || d.SnapshotID != b.BatchID ||
			d.NodeID != n.Binding.NodeID || d.CapturedAt.IsZero() || offset != 0 || d.MonotonicOffsetNS < 0 ||
			d.Reporting != n.Reporting || d.Lifecycle != n.Lifecycle || d.Capabilities != n.Capabilities ||
			(d.TransportMode != protocol.TransportModeSchemeATailnetHTTP && d.TransportMode != protocol.TransportModeSchemeCPublicDomainHTTPS) ||
			d.ClockOffsetKnown || d.ClockOffsetMs != nil || d.TimeQualityWarning || d.Findings != nil {
			return false
		}
		switch d.OfflineCacheStatus {
		case protocol.OfflineCacheEmpty, protocol.OfflineCacheBuffering, protocol.OfflineCacheDegradedDropped:
		default:
			return false
		}
		n.LatestDiagnostic = nil
	}
	return ValidSnapshot(n)
}

// ValidBatchForChannel also verifies the channel against the trusted origin.
func ValidBatchForChannel(b *protocol.TelemetryBatch, channel protocol.TransportMode) bool {
	return (channel == protocol.TransportModeSchemeATailnetHTTP || channel == protocol.TransportModeSchemeCPublicDomainHTTPS) &&
		ValidBatch(b) && (b.Node.LatestDiagnostic == nil || b.Node.LatestDiagnostic.TransportMode == channel)
}

func ValidBinding(b protocol.TailnetBinding) bool {
	return b.Validate() == nil && b.ControlURL == "https://controlplane.tailscale.com" && b.NodeKey == "" &&
		ValidID(b.NodeID) && ValidID(b.TailnetID) && (b.TailnetIPv4 != "" || b.TailnetIPv6 != "")
}

// Only the fields produced by the passive collector are enabled. In particular,
// never persist raw endpoints, full DNS names, per-path counters or free-form data.
func ValidSnapshot(n protocol.NodeSnapshot) bool {
	if !ValidBinding(n.Binding) || n.AgentMode != protocol.AgentModeLite || n.ProbeMode != protocol.ProbeModePassive ||
		n.Lifecycle != protocol.LifecycleRunning || n.Reporting != protocol.ReportingUnknown ||
		n.Capabilities != (protocol.Capabilities{CanReadPathKind: true}) ||
		n.AgentVersion != "" || n.UpstreamCommit != "" || n.Underlay != nil || n.LatestDiagnostic != nil ||
		!n.Presence.IsValid() || (n.Hostname != "" && !ValidHost(n.Hostname)) ||
		(n.OS != "" && (!ValidID(n.OS) || len(n.OS) > 32)) {
		return false
	}
	seen := make(map[string]bool, len(n.Peers))
	now, limits := time.Now(), protocol.DefaultClockConfig()
	for _, p := range n.Peers {
		if p.PeerNodeID == n.Binding.NodeID || !ValidID(p.PeerNodeID) || seen[p.PeerNodeID] ||
			!p.Presence.IsValid() || (p.Presence.KeyExpired && p.Activity != protocol.ActivityUnknown) ||
			p.ActiveEndpoint != "" || p.PeerDNSName != "" || p.DERPRegionID != 0 || p.RTTMs != nil ||
			p.DedupKey != (protocol.CounterDedupKey{}) || p.TxBytesDelta|p.RxBytesDelta|p.TxPacketsDelta|p.RxPacketsDelta != 0 ||
			p.MonotonicOffsetNS != 0 || len(p.PeerTailnetIPs) > 2 || !p.Activity.IsValid() || p.Activity == protocol.ActivityNegotiating {
			return false
		}
		seen[p.PeerNodeID] = true
		var firstFamily int
		for _, ip := range p.PeerTailnetIPs {
			addr, err := protocol.ParseTailnetIP(ip)
			if err != nil || addr.BitLen() == firstFamily || addr.String() != ip {
				return false
			}
			firstFamily = addr.BitLen()
		}
		switch p.PathType {
		case protocol.PathTypeUnknown:
			if p.Observed || p.Source != protocol.SourceUnknown || p.Confidence != protocol.ConfidenceUnknown || !p.LastSeenAt.IsZero() {
				return false
			}
		case protocol.PathTypeDirectIPv4, protocol.PathTypeDirectIPv6, protocol.PathTypePeerRelay:
			if !p.Observed || p.Activity != protocol.ActivityActive || p.Source != protocol.SourceObserved ||
				p.Confidence != protocol.ConfidenceMedium || p.LastSeenAt.IsZero() ||
				p.LastSeenAt.Sub(now) > limits.FutureQuarantineThreshold || now.Sub(p.LastSeenAt) > limits.PastQuarantineThreshold {
				return false
			}
		default:
			return false
		}
	}
	return true
}
