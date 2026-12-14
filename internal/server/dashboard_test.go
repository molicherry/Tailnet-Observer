package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestDashboardEvidenceWindows(t *testing.T) {
	f := makeWebTest(t, false)
	ctx := t.Context()
	now := time.Now().UTC()
	a := dashboardAPI{cfg: f.cfg, db: f.db, now: func() time.Time { return now }}
	load := func() dashboardView {
		t.Helper()
		v, err := a.snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := load(); v.Collector != nil || v.Links == nil || len(v.Links) != 0 {
		t.Fatal("unexpected data before registration")
	}
	ns := f.cfg.Namespace
	binding := protocol.TailnetBinding{ControlURL: "https://controlplane.tailscale.com", TailnetID: ns.TailnetID, NodeID: ns.LocalNodeID, TailnetIPv4: "100.64.0.3"}
	other := binding
	other.NodeID = "unrelated"
	if err := f.db.Register(ctx, "other", "unrelated", other); err != nil {
		t.Fatal(err)
	}
	if load().Collector != nil {
		t.Fatal("exposed another collector")
	}
	if err := f.db.Register(ctx, f.cfg.AgentID, ns.InstanceID, binding); err != nil {
		t.Fatal(err)
	}
	if c := load().Collector; c == nil || c.SampledAt != nil || c.ReportingUntil != nil {
		t.Fatal("missing sample presented as available")
	}
	captured := now.Add(-5 * time.Second)
	known := protocol.PeerLinkSample{PeerNodeID: "peer", PeerTailnetIPs: []string{"100.64.0.7"},
		Activity: protocol.ActivityActive, Observed: true, PathType: protocol.PathTypeDirectIPv4,
		Source: protocol.SourceObserved, Confidence: protocol.ConfidenceMedium, LastSeenAt: captured.Add(-time.Second)}
	monitor := known
	monitor.PeerNodeID = ns.ServerNodeID
	uncertain := protocol.PeerLinkSample{PeerNodeID: "idle", Activity: protocol.ActivityIdle, PathType: protocol.PathTypeUnknown}
	batch := &protocol.TelemetryBatch{SchemaVersion: 1, BatchID: "once", SentAt: now, TargetNamespaceKey: ns.Key(),
		IdempotencyKey: protocol.IdempotencyKey{AgentID: f.cfg.AgentID, InstanceID: ns.InstanceID, SessionID: "boot", Sequence: 1},
		Node: protocol.NodeSnapshot{Binding: binding, AgentMode: protocol.AgentModeLite, Lifecycle: protocol.LifecycleRunning,
			Hostname: "laptop", OS: "windows", Capabilities: protocol.Capabilities{CanReadPathKind: true},
			Peers: []protocol.PeerLinkSample{known, uncertain, monitor}}}
	if _, err := f.db.Ingest(ctx, batch); err != nil {
		t.Fatal(err)
	}
	if v := load(); v.Collector.FreshUntil != nil || v.Links[0].Path != protocol.PathTypeUnknown {
		t.Fatal("legacy snapshot guessed current")
	}
	batch.IdempotencyKey.Sequence++
	batch.Node.Presence = protocol.NodePresence{MachineName: "desk-1", Online: new(true)}
	batch.Node.Peers[0].Presence = protocol.NodePresence{MachineName: "lab-2", Online: new(false)}
	batch.Node.Peers[1].Presence = protocol.NodePresence{MachineName: "lab-3", Online: new(true)}
	batch.Node.LatestDiagnostic = &protocol.DiagnosticSnapshot{CapturedAt: now, NodeID: ns.LocalNodeID, SnapshotID: "diagnostic-private", BootID: "never-show",
		TransportMode: ns.Channel, OfflineCacheStatus: protocol.OfflineCacheEmpty}
	if _, err := f.db.Ingest(ctx, batch); err != nil {
		t.Fatal(err)
	}
	v := load()
	if v.Collector.MachineName != "desk-1" || v.Collector.Online == nil || !*v.Collector.Online ||
		len(v.Links) != 3 || v.Links[0].MachineName != "lab-2" || v.Links[0].Online == nil || *v.Links[0].Online ||
		v.Links[1].Online == nil || !*v.Links[1].Online || v.Links[2].Online != nil {
		t.Fatal("dashboard did not preserve independent node-level evidence")
	}
	if v.Collector.Hostname != "laptop" || v.Collector.Cache != "empty" || !v.Collector.CanReadPath || len(v.Links) != 3 ||
		v.Links[0].Path != "direct_ipv4" || v.Links[0].ObserverServer || v.Links[1].Activity != "idle" || !v.Links[2].ObserverServer {
		t.Fatal("directed evidence missing")
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"never-show", "diagnostic-private", "unrelated", "tailnet_id", "rtt_ms", "control_url", "session_id", "key_expiry", "active_endpoint"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("unexpected %s", forbidden)
		}
	}
	now = *v.Links[0].PathUntil
	if l := load().Links[0]; l.Path != "unknown" || l.Activity != "active" || l.ObservedAt != nil {
		t.Fatal("old path still live")
	}
	now = *v.Collector.FreshUntil
	old := load()
	if old.Collector.MachineName != "desk-1" || old.Collector.Online != nil ||
		old.Links[0].MachineName != "lab-2" || old.Links[0].Online != nil || old.Links[1].Online != nil {
		t.Fatal("stale snapshot lost names or continued reporting live status")
	}
	if old.Collector.Lifecycle != "unknown" || old.Links[0].Activity != "unknown" || old.Links[0].Confidence != "unknown" ||
		!old.Collector.ReportingUntil.After(now) {
		t.Fatal("stale path extrapolated or collector deemed unavailable too early")
	}
	if !v.Collector.ReportingUntil.Equal(v.Collector.ReceivedAt.Add(90 * time.Second)) {
		t.Fatal("incorrect reporting time")
	}
	if got := windowEnd(now.Add(time.Hour), now); !got.Equal(now.Add(time.Minute)) {
		t.Fatal("future timestamp extended lifetime")
	}
	if windowEnd(now.Add(-2*time.Hour), now).After(now) {
		t.Fatal("late delivery looks fresh")
	}
}

func TestDashboardExpiryProjection(t *testing.T) {
	p := protocol.NodePresence{MachineName: "peer", Online: new(false), KeyExpired: true, KeyExpiry: time.Now().UTC()}
	d := projectPresence(p, true)
	if d.Online == nil || *d.Online || !d.KeyExpired || d.KeyExpiry != p.KeyExpiry {
		t.Fatal("expired peer lost its independent offline state or expiry")
	}
	raw, err := json.Marshal(d)
	if err != nil || !strings.Contains(string(raw), `"online":false`) || !strings.Contains(string(raw), `"key_expiry":`) {
		t.Fatal("current projection missing explicit offline or expiry evidence")
	}
	if stale := projectPresence(p, false); stale != (dashboardPresence{MachineName: "peer"}) {
		t.Fatal("expired marker still live after the observation window")
	}
}
