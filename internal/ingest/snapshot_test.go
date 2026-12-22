package ingest

import (
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestPassiveProfile(t *testing.T) {
	n := protocol.NodeSnapshot{
		Binding:  protocol.TailnetBinding{NodeID: "node", TailnetID: "tn", ControlURL: "https://controlplane.tailscale.com", TailnetIPv4: "100.64.0.1"},
		Hostname: "desktop", AgentMode: protocol.AgentModeLite, ProbeMode: protocol.ProbeModePassive,
		Lifecycle: protocol.LifecycleRunning, Reporting: protocol.ReportingUnknown,
		Capabilities: protocol.Capabilities{CanReadPathKind: true},
	}
	p := protocol.PeerLinkSample{PeerNodeID: "peer", Activity: protocol.ActivityActive, PathType: protocol.PathTypeDirectIPv6,
		Source: protocol.SourceObserved, Confidence: protocol.ConfidenceMedium, Observed: true, LastSeenAt: time.Now(),
		PeerTailnetIPs: []string{"100.64.0.2", "fd7a:115c:a1e0::2"}}
	idle := protocol.PeerLinkSample{PeerNodeID: "idle", Activity: protocol.ActivityIdle, PathType: protocol.PathTypeUnknown,
		Source: protocol.SourceUnknown, Confidence: protocol.ConfidenceUnknown}
	n.Peers = []protocol.PeerLinkSample{p, idle}
	b := protocol.TelemetryBatch{Node: n, BatchID: "batch", IdempotencyKey: protocol.IdempotencyKey{AgentID: "ag", SessionID: "session"}}
	if !ValidBatch(&b) {
		t.Fatal("valid passive snapshot rejected")
	}
	b.Node.Presence = protocol.NodePresence{MachineName: "desk-2", Online: new(true), KeyExpiry: time.Now().UTC().Add(24 * time.Hour)}
	b.Node.Peers[1].Presence = protocol.NodePresence{MachineName: "sleepy", Online: new(false)}
	if !ValidBatch(&b) {
		t.Fatal("valid names and independent online observations rejected")
	}
	b.Node.Presence.MachineName = "full.example.invalid"
	if ValidBatch(&b) {
		t.Fatal("accepted full collector domain")
	}
	b.Node.Presence = protocol.NodePresence{}
	for label, mutate := range map[string]func(*protocol.PeerLinkSample){
		"peer domain":       func(v *protocol.PeerLinkSample) { v.Presence.MachineName = "full.example.invalid" },
		"peer key":          func(v *protocol.PeerLinkSample) { v.Presence.MachineName = "TSKEY-private" },
		"peer URL":          func(v *protocol.PeerLinkSample) { v.Presence.MachineName = "https://login.invalid" },
		"expiry offset":     func(v *protocol.PeerLinkSample) { v.Presence.KeyExpiry = time.Now().In(time.FixedZone("zone", 3600)) },
		"expired with path": func(v *protocol.PeerLinkSample) { v.Presence.KeyExpired = true },
		"future":            func(v *protocol.PeerLinkSample) { v.LastSeenAt = time.Now().Add(time.Hour) },
		"stale":             func(v *protocol.PeerLinkSample) { v.LastSeenAt = time.Now().Add(-400 * 24 * time.Hour) },
		"private":           func(v *protocol.PeerLinkSample) { v.ActiveEndpoint = "192.0.2.2:443" },
		"fakeip":            func(v *protocol.PeerLinkSample) { v.PeerTailnetIPs = []string{"198.18.0.1"} },
		"duplicate":         func(v *protocol.PeerLinkSample) { v.PeerNodeID = "idle" },
		"self":              func(v *protocol.PeerLinkSample) { v.PeerNodeID = "node" },
		"counter":           func(v *protocol.PeerLinkSample) { v.TxBytesDelta = 42 },
		"inferred":          func(v *protocol.PeerLinkSample) { v.PathType = protocol.PathTypeDERP },
		"unknown":           func(v *protocol.PeerLinkSample) { v.PathType = protocol.PathTypeUnknown },
		"secret":            func(v *protocol.PeerLinkSample) { v.PeerNodeID = "tskey-secret" },
	} {
		b.Node.Peers[0] = p
		mutate(&b.Node.Peers[0])
		if ValidBatch(&b) {
			t.Errorf("accepted %s", label)
		}
	}
}

func TestPrivateOrigin(t *testing.T) {
	ns := protocol.NamespaceBinding{ServerNodeID: "server", TailnetID: "tn", LocalNodeID: "node", InstanceID: "instance",
		ServerURL: "https://observer.example.com", Channel: protocol.TransportModeSchemeCPublicDomainHTTPS}
	if Target(ns) == nil {
		t.Fatal("valid origin rejected")
	}
	for _, raw := range []string{"http://observer.example.com", "https://host/path", "https://host?token=private", "https://user@host", "https://host#frag"} {
		ns.ServerURL = raw
		if Target(ns) != nil {
			t.Error("accepted non-origin or mismatched scheme")
		}
	}
}

func TestLiteCaptureMetadata(t *testing.T) {
	n := protocol.NodeSnapshot{
		Binding:   protocol.TailnetBinding{NodeID: "node", TailnetID: "tn", ControlURL: "https://controlplane.tailscale.com", TailnetIPv4: "100.64.0.1"},
		AgentMode: protocol.AgentModeLite, ProbeMode: protocol.ProbeModePassive,
		Lifecycle: protocol.LifecycleRunning, Reporting: protocol.ReportingUnknown,
		Capabilities: protocol.Capabilities{CanReadPathKind: true},
	}
	b := protocol.TelemetryBatch{Node: n, BatchID: "batch", BootID: "boot",
		IdempotencyKey: protocol.IdempotencyKey{AgentID: "ag", SessionID: "session", InstanceID: "instance", Sequence: 1}}
	const a, c = protocol.TransportModeSchemeATailnetHTTP, protocol.TransportModeSchemeCPublicDomainHTTPS
	d := protocol.DiagnosticSnapshot{
		SnapshotID: b.BatchID, BootID: b.BootID, NodeID: n.Binding.NodeID, CapturedAt: time.Now().UTC(),
		Lifecycle: n.Lifecycle, Reporting: n.Reporting, Capabilities: n.Capabilities,
		TransportMode: a, OfflineCacheStatus: protocol.OfflineCacheEmpty,
	}
	if !ValidBatchForChannel(&b, a) || ValidBatchForChannel(&b, protocol.TransportModeTunnelPublicFallback) {
		t.Fatal("incorrect legacy snapshot handling")
	}
	b.Node.LatestDiagnostic = &d
	for _, state := range []protocol.OfflineCacheStatus{protocol.OfflineCacheEmpty, protocol.OfflineCacheBuffering, protocol.OfflineCacheDegradedDropped} {
		d.OfflineCacheStatus = state
		for _, channel := range []protocol.TransportMode{a, c} {
			d.TransportMode = channel
			if !ValidBatchForChannel(&b, channel) || ValidSnapshot(b.Node) ||
				ValidBatchForChannel(&b, a) == ValidBatchForChannel(&b, c) {
				t.Fatal("capture metadata not confined to its bound channel and batch")
			}
		}
	}
	for name, edit := range map[string]func(*protocol.DiagnosticSnapshot){
		"snapshot":        func(x *protocol.DiagnosticSnapshot) { x.SnapshotID = "other" },
		"boot":            func(x *protocol.DiagnosticSnapshot) { x.BootID = "other" },
		"node":            func(x *protocol.DiagnosticSnapshot) { x.NodeID = "other" },
		"unobserved":      func(x *protocol.DiagnosticSnapshot) { x.CapturedAt = time.Time{} },
		"zone":            func(x *protocol.DiagnosticSnapshot) { x.CapturedAt = x.CapturedAt.In(time.FixedZone("test", 3600)) },
		"offset":          func(x *protocol.DiagnosticSnapshot) { x.MonotonicOffsetNS = -1 },
		"lifecycle":       func(x *protocol.DiagnosticSnapshot) { x.Lifecycle = "" },
		"reporting":       func(x *protocol.DiagnosticSnapshot) { x.Reporting = "" },
		"capabilities":    func(x *protocol.DiagnosticSnapshot) { x.Capabilities = protocol.Capabilities{} },
		"fallback":        func(x *protocol.DiagnosticSnapshot) { x.TransportMode = protocol.TransportModeTunnelPublicFallback },
		"unsupported":     func(x *protocol.DiagnosticSnapshot) { x.OfflineCacheStatus = protocol.OfflineCacheUnsupported },
		"offset known":    func(x *protocol.DiagnosticSnapshot) { x.ClockOffsetKnown = true },
		"measured offset": func(x *protocol.DiagnosticSnapshot) { x.ClockOffsetMs = new(float64) },
		"warning":         func(x *protocol.DiagnosticSnapshot) { x.TimeQualityWarning = true },
		"findings": func(x *protocol.DiagnosticSnapshot) {
			x.Findings = []protocol.DiagnosticFinding{{Summary: "unrestricted"}}
		},
	} {
		invalid, altered := b, d
		edit(&altered)
		invalid.Node.LatestDiagnostic = &altered
		if ValidBatch(&invalid) {
			t.Errorf("accepted %s", name)
		}
	}
	b.BootID, d.BootID = "", ""
	if ValidBatch(&b) {
		t.Fatal("accepted missing boot identity")
	}
}
