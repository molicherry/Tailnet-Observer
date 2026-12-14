package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"tailscale.com/net/memnet"
)

func TestHistoryDirectionAndTotals(t *testing.T) {
	ns := protocol.NamespaceBinding{LocalNodeID: "local", ServerNodeID: "monitor"}
	report, err := history.Build(t.Context(), nil, time.Now(), false)
	if err != nil {
		t.Fatal(err)
	}
	r := server.LinkHistory{Source: "local", Target: "monitor", ObserverServer: true, Report: report}
	if !expectedHistory(r, ns, "monitor") || expectedHistory(r, ns, "peer") {
		t.Fatal("unexpected target verification")
	}
	r.ObserverServer = false
	if expectedHistory(r, ns, "monitor") {
		t.Fatal("confused monitor and business link")
	}
	r.Target = "peer"
	if !expectedHistory(r, ns, "peer") {
		t.Fatal("rejected peer")
	}
	r.Source = "other"
	if expectedHistory(r, ns, "peer") {
		t.Fatal("wrong source")
	}
	r.Source = "local"
	r.Totals[history.Direct6] = 1000
	if expectedHistory(r, ns, "peer") {
		t.Fatal("over-counted window")
	}
	r.Totals[history.Gap] -= 1000
	r.Totals["unknown-new-kind"] = 0
	if expectedHistory(r, ns, "peer") {
		t.Fatal("unexpected aggregation")
	}
}

func TestRejectUnsafeHistoryArguments(t *testing.T) {
	for _, id := range []string{"", "../other", "/nodes", "%2F", "a?b", "a#b", "a b"} {
		if err := run(t.Context(), []string{"lite-history", t.TempDir(), id}); !errors.Is(err, errProfile) {
			t.Fatalf("invalid history identifier accepted: %v", err)
		}
	}
}

func TestPairedHistoryReadOffline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, cfg := fixture()
	ns := cfg.Namespace
	reader, writer := rand.Text(), rand.Text()
	c := liteCredential{Namespace: ns, Role: "reader", Token: reader}
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "private.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	h, err := server.NewPrivateHandler(db, server.PrivateConfig{
		Namespace: ns, AgentID: cfg.AgentID, ReaderNodeID: ns.LocalNodeID, AgentDigest: sha256.Sum256([]byte(writer)), ReaderDigest: sha256.Sum256([]byte(reader)),
		WhoIs: func(context.Context, string) (string, error) { return ns.LocalNodeID, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	binding := protocol.TailnetBinding{NodeID: ns.LocalNodeID, TailnetID: ns.TailnetID, ControlURL: "https://controlplane.tailscale.com", TailnetIPv4: "100.64.0.2"}
	if err := db.Register(ctx, cfg.AgentID, ns.InstanceID, binding); err != nil {
		t.Fatal(err)
	}
	caps := protocol.Capabilities{CanReadPathKind: true}
	for i := range 2 {
		at := time.Now().UTC().Add(time.Duration(i-2) * 30 * time.Second)
		id := rand.Text()
		b := protocol.TelemetryBatch{SchemaVersion: 1, BatchID: id, BootID: "boot", SentAt: at, TargetNamespaceKey: ns.Key(),
			IdempotencyKey: protocol.IdempotencyKey{AgentID: cfg.AgentID, InstanceID: ns.InstanceID, SessionID: "session", Sequence: uint64(i + 1)},
			Node: protocol.NodeSnapshot{Binding: binding, AgentMode: protocol.AgentModeLite, ProbeMode: protocol.ProbeModePassive, Lifecycle: protocol.LifecycleRunning, Reporting: protocol.ReportingUnknown, Capabilities: caps,
				LatestDiagnostic: &protocol.DiagnosticSnapshot{CapturedAt: at, SnapshotID: id, BootID: "boot", NodeID: ns.LocalNodeID, TransportMode: ns.Channel, MonotonicOffsetNS: int64(i) * int64(30*time.Second), Lifecycle: protocol.LifecycleRunning, Reporting: protocol.ReportingUnknown, OfflineCacheStatus: protocol.OfflineCacheEmpty, Capabilities: caps},
				Peers: []protocol.PeerLinkSample{
					{PeerNodeID: ns.ServerNodeID, Activity: protocol.ActivityIdle, PathType: protocol.PathTypeUnknown, Source: protocol.SourceUnknown, Confidence: protocol.ConfidenceUnknown},
					{PeerNodeID: "peer", Activity: protocol.ActivityIdle, PathType: protocol.PathTypeUnknown, Source: protocol.SourceUnknown, Confidence: protocol.ConfidenceUnknown},
				}}}
		if _, err := db.Ingest(ctx, &b); err != nil {
			t.Fatal(err)
		}
	}
	d := new(inMemoryDialer)
	ln := memnet.Listen("100.64.0.1:8080")
	d.current.Store(ln)
	done := make(chan error, 1)
	go func() { done <- serve(ctx, ln, h) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	policy := sdk.DialPolicyConfig{ServerBaseURL: ns.ServerURL, ExpectedServerNodeID: ns.ServerNodeID, TransportMode: ns.Channel, AllowTailnetHTTP: true, TailnetDialer: d,
		VerifyTailnetPeer: func(context.Context, netip.Addr, string) error { return nil }}
	for _, id := range []string{"", "peer"} {
		if err := showLiteHistory(ctx, policy, c, id); err != nil {
			t.Fatal(err)
		}
	}
	for _, list := range []bool{false, true} {
		var report strings.Builder
		if err := showLiteLinks(ctx, policy, c, list, &report); err != nil || !strings.Contains(report.String(), "Business 1, monitor 1") ||
			strings.Contains(report.String(), " -> ") != list || strings.Contains(report.String(), reader) {
			t.Fatal("paired current links read failed")
		}
	}
	reject := func(p sdk.DialPolicyConfig, bad liteCredential, id string) {
		t.Helper()
		err := showLiteHistory(ctx, p, bad, id)
		if err == nil || strings.Contains(err.Error(), reader) || strings.Contains(err.Error(), writer) || strings.Contains(err.Error(), "100.64.") {
			t.Fatal("expected a sanitized failure")
		}
	}
	reject(policy, c, "invisible")
	reject(policy, c, ns.LocalNodeID)
	bad := c
	bad.Token = writer
	reject(policy, bad, "")
	var rejected strings.Builder
	if err := showLiteLinks(ctx, policy, bad, true, &rejected); err == nil || rejected.Len() != 0 {
		t.Fatal("writer allowed to read topology")
	}
	bad = c
	bad.Role = "writer"
	reject(policy, bad, "")
	policy.VerifyTailnetPeer = func(context.Context, netip.Addr, string) error { return sdk.ErrPeerVerificationFailed }
	reject(policy, c, "")
	if err := showLiteLinks(ctx, policy, c, false, &rejected); err == nil || rejected.Len() != 0 {
		t.Fatal("unverified peer allowed to serve current links")
	}
}
