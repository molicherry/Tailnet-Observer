package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"tailscale.com/ipn/store"
)

// Only test state is created. The dedicated identity is never started on a
// network. Its real file-store validation, stores and HTTP handlers still run.
func prepareSyntheticStandalone(t *testing.T, ctx context.Context, root string) fieldPair {
	t.Helper()
	p, _ := pairedServiceFixture(t)
	plan, err := planInit(root, modeStandalone, nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "tsnet")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	st, err := store.NewFileStore(discardLog, filepath.Join(dir, "tailscaled.state"))
	if err != nil {
		t.Fatal("temporary dedicated state")
	}
	syntheticEnrollment(t, st)
	grant, err := serverGrant(p, "TOP1OK."+serviceProof(p, "client"))
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.publish(ctx, grant); err != nil {
		t.Fatal(err)
	}
	return p
}

type announceListener struct {
	net.Listener
	ready chan struct{}
	once  sync.Once
}

func (l *announceListener) Accept() (net.Conn, error) {
	l.once.Do(func() { close(l.ready) })
	return l.Listener.Accept()
}

func startTestProfile(t *testing.T, parent context.Context, root string, opener endpointOpener) func() {
	t.Helper()
	ctx, stop := context.WithCancel(parent)
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- serveSelected(ctx, root, false, func(ctx context.Context, dir string, cfg *listenerConfig) (privateEndpoint, error) {
			ep, err := opener(ctx, dir, cfg)
			if err != nil {
				return privateEndpoint{}, err
			}
			ep.listener = &announceListener{Listener: ep.listener, ready: ready}
			return ep, nil
		})
	}()
	select {
	case <-ready:
	case err := <-done:
		stop()
		t.Fatalf("profile stopped before accepting connections: %v", err)
	case <-ctx.Done():
		stop()
		t.Fatal("profile activation timeout")
	}
	finish := sync.OnceFunc(func() {
		stop()
		select {
		case e := <-done:
			if e != nil {
				t.Errorf("profile shutdown: %v", e)
			}
		case <-time.After(10 * time.Second):
			t.Error("profile did not stop")
		}
	})
	t.Cleanup(finish)
	return finish
}

func checkSelection(t *testing.T, root string, expect modeSelection) {
	t.Helper()
	s, err := readServerSelection(root)
	if err != nil || s != expect {
		t.Fatal("wrong selected, pending or failed mode")
	}
	dir, err := activeAdminDir(root, false)
	if err != nil || dir != expect.active.dir(root) {
		t.Fatal("mismatched administrative profile")
	}
}

func checkSyntheticStandalone(t *testing.T, ctx context.Context, root string, p fieldPair) {
	t.Helper()
	host := new(serviceMemoryHost)
	stop := startTestProfile(t, ctx, root, func(_ context.Context, dir string, cfg *listenerConfig) (privateEndpoint, error) {
		if dir != root || cfg.host != nil || cfg.grant.Namespace != p.ns {
			return privateEndpoint{}, errModeProfile
		}
		if _, err := existingServer(filepath.Join(root, "tsnet"), p.dst.id); err != nil {
			return privateEndpoint{}, err
		}
		cfg.identity.client, _ = fixture()
		cfg.grant.WhoIs = func(ctx context.Context, _ string) (string, error) { return cfg.identity.whoIs(ctx, remote) }
		ln, err := host.Listen(cfg.listenAddress())
		if err != nil {
			return privateEndpoint{}, err
		}
		return privateEndpoint{listener: ln, close: func() error { return nil }}, nil
	})
	defer stop()
	checkSelection(t, root, modeSelection{active: modeStandalone})
	policy := sdk.DialPolicyConfig{
		ServerBaseURL: p.ns.ServerURL, ExpectedServerNodeID: p.dst.id, TransportMode: p.ns.Channel,
		AllowTailnetHTTP: true, ServerTailnetIP: p.dst.ip.String(), TailnetDialer: host,
		VerifyTailnetPeer: func(_ context.Context, ip netip.Addr, want string) error {
			if ip != p.dst.ip || want != p.dst.id {
				return sdk.ErrPeerVerificationFailed
			}
			return nil
		},
	}
	if nodes, ok := readCheckNodes(ctx, policy, p.reader, http.StatusOK); !ok || len(nodes) != 0 {
		t.Fatal("standalone read crossed profile boundary")
	}
	if _, ok := readCheckNodes(ctx, policy, p.writer, http.StatusUnauthorized); !ok {
		t.Fatal("writer accepted as reader")
	}
}

func TestHostSwitchIsolationAndRecovery(t *testing.T) {
	if !serviceAccount() {
		if e := runSelectedServer(t.Context(), modeRoot(t), false); !errors.Is(e, errProfile) {
			t.Fatal("privileged execution allowed")
		}
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	root := modeRoot(t)
	p := prepareSyntheticStandalone(t, ctx, root)
	checkSyntheticStandalone(t, ctx, root, p)
	plan, err := planInit(root, modeHost, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _, cfg := fakeHostIdentity(false)
	if err := plan.publish(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	// A host may be prepared while the original still has traffic. Commit
	// two frames so recovery must retain a measurable interval, not just a file.
	checkModeHistory(t, ctx, root, modeStandalone, true)
	// Simulate an already staged switch followed by an unavailable host.
	stage := modeSelection{active: modeStandalone, pending: modeHost}
	if err := writeSelection(ctx, root, stage); err != nil {
		t.Fatal(err)
	}
	rollback := new(serviceMemoryHost)
	run := func() func() {
		return startTestProfile(t, ctx, root, func(ctx context.Context, dir string, c *listenerConfig) (privateEndpoint, error) {
			if c.host != nil {
				return privateEndpoint{}, errHostListen
			}
			if dir != root || c.grant.Namespace != p.ns {
				return privateEndpoint{}, errProfile
			}
			ln, err := rollback.Listen(c.listenAddress())
			return privateEndpoint{listener: ln, close: func() error { return nil }}, err
		})
	}
	stop := run()
	checkSelection(t, root, modeSelection{active: modeStandalone, failed: modeHost})
	stop()
	stop = run()
	checkSelection(t, root, modeSelection{active: modeStandalone, failed: modeHost})
	stop()
	if rollback.listens != 2 {
		t.Fatal("unexpected retries")
	}
	if _, err := os.Stat(filepath.Join(plan.dir(), "private.sqlite")); !os.IsNotExist(err) {
		t.Fatal("opened the unverified host store")
	}
	checkModeHistory(t, ctx, root, modeStandalone, false)
	if err := writeSelection(ctx, root, stage); err != nil {
		t.Fatal(err)
	}
	host := new(serviceMemoryHost)
	stop = startTestProfile(t, ctx, root, func(_ context.Context, dir string, c *listenerConfig) (privateEndpoint, error) {
		if dir != plan.dir() || c.host == nil || c.grant.Namespace != cfg.Namespace {
			return privateEndpoint{}, errProfile
		}
		ln, err := host.Listen(c.listenAddress())
		return privateEndpoint{listener: ln, close: func() error { return nil }}, err
	})
	checkSelection(t, root, modeSelection{active: modeHost})
	stop()
	checkModeHistory(t, ctx, root, modeHost, true)
	if err := serverModeCommand(ctx, root, []string{"switch", "standalone"}); err != nil {
		t.Fatal(err)
	}
	stop = run()
	checkSelection(t, root, modeSelection{active: modeStandalone})
	stop()
	checkModeHistory(t, ctx, root, modeStandalone, false)
	checkModeHistory(t, ctx, root, modeHost, false)
}

func checkModeHistory(t *testing.T, ctx context.Context, root string, mode serverMode, seed bool) {
	t.Helper()
	cfg, err := profileConfig(root, mode)
	if err != nil {
		t.Fatal(err)
	}
	db, err := storage.Open(ctx, filepath.Join(mode.dir(root), "private.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	ns, agent := cfg.grant.Namespace, cfg.grant.AgentID
	peer := string(mode) + "-peer"
	if seed {
		if rows, err := db.Nodes(ctx, ns.TailnetID); err != nil || len(rows) != 0 {
			t.Fatal("foreign history or grant", err)
		}
		const boot = "boot"
		caps := protocol.Capabilities{CanReadPathKind: true}
		binding := protocol.TailnetBinding{ControlURL: "https://controlplane.tailscale.com", TailnetID: ns.TailnetID, NodeID: ns.LocalNodeID, TailnetIPv4: "100.64.0.3"}
		if err := db.Register(ctx, agent, ns.InstanceID, binding); err != nil {
			t.Fatal(err)
		}
		start := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
		for i, id := range []string{"oldest", "next"} {
			delta := time.Duration(i) * 30 * time.Second
			at := start.Add(delta)
			b := protocol.TelemetryBatch{
				SchemaVersion: protocol.CurrentSchemaVersion, BatchID: id, BootID: boot, SentAt: at, TargetNamespaceKey: ns.Key(),
				IdempotencyKey: protocol.IdempotencyKey{AgentID: agent, InstanceID: ns.InstanceID, SessionID: "session", Sequence: uint64(i + 1)},
				Node: protocol.NodeSnapshot{Binding: binding, OS: "windows", AgentMode: protocol.AgentModeLite, ProbeMode: protocol.ProbeModePassive, Reporting: protocol.ReportingUnknown, Lifecycle: protocol.LifecycleRunning, Capabilities: caps,
					LatestDiagnostic: &protocol.DiagnosticSnapshot{NodeID: ns.LocalNodeID, BootID: boot, SnapshotID: id, CapturedAt: at, MonotonicOffsetNS: int64(delta), TransportMode: ns.Channel, OfflineCacheStatus: protocol.OfflineCacheEmpty, Reporting: protocol.ReportingUnknown, Lifecycle: protocol.LifecycleRunning, Capabilities: caps},
					Peers:            []protocol.PeerLinkSample{{PeerNodeID: peer, PathType: protocol.PathTypeDirectIPv4, Observed: true, Activity: protocol.ActivityActive, Source: protocol.SourceObserved, Confidence: protocol.ConfidenceMedium, LastSeenAt: at.Add(-time.Second)}},
				},
			}
			if !ingest.ValidBatchForChannel(&b, ns.Channel) {
				t.Fatal("invalid historical fixture")
			}
			if _, err := db.Ingest(ctx, &b); err != nil {
				t.Fatal(err)
			}
		}
	}
	h, err := db.LinkHistory(ctx, ns, agent, peer, time.Now().UTC())
	if err != nil || h.Samples != 2 || h.Totals.KnownMS() != 30000 {
		t.Fatal("measured history not preserved", mode, err, h.Samples, h.Totals.KnownMS())
	}
}
