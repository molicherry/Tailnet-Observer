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
	for label, mutate := range map[string]func(*protocol.PeerLinkSample){
		"future":    func(v *protocol.PeerLinkSample) { v.LastSeenAt = time.Now().Add(time.Hour) },
		"stale":     func(v *protocol.PeerLinkSample) { v.LastSeenAt = time.Now().Add(-400 * 24 * time.Hour) },
		"private":   func(v *protocol.PeerLinkSample) { v.ActiveEndpoint = "192.0.2.2:443" },
		"fakeip":    func(v *protocol.PeerLinkSample) { v.PeerTailnetIPs = []string{"198.18.0.1"} },
		"duplicate": func(v *protocol.PeerLinkSample) { v.PeerNodeID = "idle" },
		"self":      func(v *protocol.PeerLinkSample) { v.PeerNodeID = "node" },
		"counter":   func(v *protocol.PeerLinkSample) { v.TxBytesDelta = 42 },
		"inferred":  func(v *protocol.PeerLinkSample) { v.PathType = protocol.PathTypeDERP },
		"unknown":   func(v *protocol.PeerLinkSample) { v.PathType = protocol.PathTypeUnknown },
		"secret":    func(v *protocol.PeerLinkSample) { v.PeerNodeID = "tskey-secret" },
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
