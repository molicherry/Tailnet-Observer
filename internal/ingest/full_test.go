package ingest

import (
	"crypto/sha256"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func passiveWriter(full bool) *protocol.TelemetryBatch {
	at := time.Now().UTC().Truncate(time.Millisecond)
	ns := protocol.NamespaceBinding{ServerNodeID: "server", TailnetID: "lab", ServerURL: "http://100.64.0.2:8080", Channel: protocol.TransportModeSchemeATailnetHTTP}
	id, ns := WriterIdentity(ns, "host", sha256.Sum256([]byte("synthetic")), full)
	const core = "mc-0123456789abcdef0123456789abcdef"
	node := protocol.NodeSnapshot{
		AgentMode: WriterMode(id), OS: "linux", ProbeMode: protocol.ProbeModePassive, Reporting: protocol.ReportingUnknown, Lifecycle: protocol.LifecycleRunning,
		Binding: protocol.TailnetBinding{ControlURL: "https://controlplane.tailscale.com", NodeID: ns.LocalNodeID, TailnetID: ns.TailnetID, TailnetIPv4: "100.64.0.1"},
		Peers:   []protocol.PeerLinkSample{{PeerNodeID: "peer", Activity: protocol.ActivityActive, PathType: protocol.PathTypeDirectIPv6, Observed: true, Source: protocol.SourceObserved, Confidence: protocol.ConfidenceMedium, LastSeenAt: at}},
	}
	b := &protocol.TelemetryBatch{SchemaVersion: protocol.CurrentSchemaVersion, BatchID: "cap", BootID: "boot", SentAt: at, TargetNamespaceKey: ns.Key(),
		IdempotencyKey: protocol.IdempotencyKey{AgentID: id, InstanceID: ns.InstanceID, SessionID: "session", Sequence: 1}}
	if full {
		node.AgentVersion, node.UpstreamCommit, node.Capabilities = FullVersion, FullRevision, FullCapabilities()
		node.Peers[0].Confidence = protocol.ConfidenceHigh
		paths := map[protocol.PathType]protocol.PathCounters{}
		for _, path := range protocol.CorePaths() {
			paths[path] = protocol.PathCounters{}
		}
		node.Core = &protocol.CoreSnapshot{SourceID: core, Peers: map[string]protocol.CorePeer{"peer": {Generation: 1, Selected: protocol.PathTypeDirectIPv6, Paths: paths}}}
		b.Events = []protocol.Event{{
			SchemaVersion: protocol.CurrentSchemaVersion, AgentID: id, InstanceID: ns.InstanceID, SessionID: "session", Sequence: 1,
			TailnetID: ns.TailnetID, SourceNodeID: ns.LocalNodeID, TargetNodeID: "peer", CounterSourceID: core,
			ObservedAt: at.Add(-time.Second), MonotonicOffsetNS: int64(time.Minute - time.Second),
			Path:  &protocol.PathTransition{Previous: protocol.PathTypeDERP, Current: protocol.PathTypeDirectIPv6},
			Event: protocol.EventPathRecovered, Severity: protocol.SeverityInfo, Source: protocol.SourceObserved, Confidence: protocol.ConfidenceHigh, ReasonCode: "unknown",
		}}
	} else {
		node.Capabilities = protocol.Capabilities{CanReadPathKind: true}
		node.CoreRef = core
	}
	node.LatestDiagnostic = &protocol.DiagnosticSnapshot{
		CapturedAt: at, BootID: b.BootID, SnapshotID: b.BatchID, NodeID: node.Binding.NodeID, MonotonicOffsetNS: int64(time.Minute),
		Capabilities: node.Capabilities, Lifecycle: node.Lifecycle, Reporting: node.Reporting, TransportMode: ns.Channel, OfflineCacheStatus: protocol.OfflineCacheEmpty,
	}
	b.Node = node
	return b
}

func TestPrivateFullProfile(t *testing.T) {
	if !ValidBatchForChannel(passiveWriter(true), protocol.TransportModeSchemeATailnetHTTP) {
		t.Fatal("valid Full capture rejected")
	}
	for name, mutate := range map[string]func(*protocol.TelemetryBatch){
		"wrong writer":      func(b *protocol.TelemetryBatch) { b.IdempotencyKey.AgentID = "lc-" + strings.Repeat("b", 32) },
		"wrong instance":    func(b *protocol.TelemetryBatch) { b.IdempotencyKey.InstanceID = "old" },
		"unknown upstream":  func(b *protocol.TelemetryBatch) { b.Node.UpstreamCommit = "unknown" },
		"unidentified core": func(b *protocol.TelemetryBatch) { b.Node.Core.SourceID = "missing" },
		"no capture time":   func(b *protocol.TelemetryBatch) { b.Node.LatestDiagnostic = nil },
		"no measurements":   func(b *protocol.TelemetryBatch) { b.Node.Core = nil },
		"peer expired":      func(b *protocol.TelemetryBatch) { b.Node.Peers[0].Presence.KeyExpired = true },
		"no peer generation": func(b *protocol.TelemetryBatch) {
			p := b.Node.Core.Peers["peer"]
			p.Generation = 0
			b.Node.Core.Peers["peer"] = p
		},
		"incomplete path set": func(b *protocol.TelemetryBatch) { delete(b.Node.Core.Peers["peer"].Paths, protocol.PathTypeDERP) },
		"invented path": func(b *protocol.TelemetryBatch) {
			p := b.Node.Core.Peers["peer"]
			delete(p.Paths, protocol.PathTypeDERP)
			p.Paths[protocol.PathTypeUnknown] = protocol.PathCounters{}
		},
		"hidden peer": func(b *protocol.TelemetryBatch) {
			p := b.Node.Core.Peers["peer"]
			delete(b.Node.Core.Peers, "peer")
			b.Node.Core.Peers["other"] = p
		},
		"inconsistent selection": func(b *protocol.TelemetryBatch) { b.Node.Peers[0].PathType = protocol.PathTypeDERP },
		"mixed evidence":         func(b *protocol.TelemetryBatch) { b.Node.CoreRef = b.Node.Core.SourceID },
		"old observation":        func(b *protocol.TelemetryBatch) { b.Node.Peers[0].LastSeenAt = b.SentAt.Add(-time.Second) },
		"wrong source":           func(b *protocol.TelemetryBatch) { b.Events[0].CounterSourceID = "mc-" + strings.Repeat("0", 32) },
		"wrong direction":        func(b *protocol.TelemetryBatch) { b.Events[0].TargetNodeID = "host" },
		"wrong sequence":         func(b *protocol.TelemetryBatch) { b.Events[0].Sequence++ },
		"wrong event type":       func(b *protocol.TelemetryBatch) { b.Events[0].Event = protocol.EventPathDegraded },
		"non-observation":        func(b *protocol.TelemetryBatch) { b.Events[0].Path.Current = protocol.PathTypeMixed },
		"same path":              func(b *protocol.TelemetryBatch) { b.Events[0].Path.Current = protocol.PathTypeDERP },
		"untrusted explanation":  func(b *protocol.TelemetryBatch) { b.Events[0].Message = "free text" },
		"bad clocks":             func(b *protocol.TelemetryBatch) { b.Events[0].MonotonicOffsetNS = 1 },
		"expired event": func(b *protocol.TelemetryBatch) {
			b.Events[0].ObservedAt = b.SentAt.Add(-MaxCoreEventAge)
			b.Events[0].MonotonicOffsetNS = 0
		},
		"future event":     func(b *protocol.TelemetryBatch) { b.Events[0].ObservedAt = b.SentAt.Add(time.Second) },
		"too many changes": func(b *protocol.TelemetryBatch) { b.Events = make([]protocol.Event, MaxCoreChanges+1) },
	} {
		t.Run(name, func(t *testing.T) {
			b := passiveWriter(true)
			mutate(b)
			if ValidBatch(b) {
				t.Fatal("invalid Full evidence accepted")
			}
		})
	}
}

func TestAdditionalLiteCoreReference(t *testing.T) {
	b := passiveWriter(false)
	if !ValidBatch(b) || ValidBatchForChannel(b, protocol.TransportModeSchemeCPublicDomainHTTPS) {
		t.Fatal("unexpected Lite channel")
	}
	if ValidSnapshot(b.Node) {
		t.Fatal("unbound snapshot could claim a core")
	}
	b.Node.OS = "windows"
	if ValidBatch(b) {
		t.Fatal("unexpected OS matched")
	}
	b = passiveWriter(false)
	b.IdempotencyKey.AgentID = "primary"
	if ValidBatch(b) {
		t.Fatal("primary matched an unproven core")
	}
	b = passiveWriter(false)
	b.Node.Core = passiveWriter(true).Node.Core
	if ValidBatch(b) {
		t.Fatal("Lite submitted Full measurements")
	}
	b = passiveWriter(false)
	b.Node.LatestDiagnostic = nil
	if ValidBatch(b) {
		t.Fatal("Lite submitted an unbounded comparison")
	}
}
