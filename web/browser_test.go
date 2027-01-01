//go:build integration && observer_web

package web_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/web"
)

// Use a loopback-only test server and an isolated browser. Chromium maps a
// reserved .test name to loopback so this really is a non-secure HTTP origin.
// The only test substitute at the HTTP boundary is the tsnet WhoIs callback.
func TestBrowser(t *testing.T) {
	runBrowser(t, "dashboard")
}

func TestBrowserPreferences(t *testing.T) {
	runBrowser(t, "preferences")
}

func TestBrowserAlerts(t *testing.T) {
	runBrowser(t, "alerts")
}

func TestBrowserLocalFull(t *testing.T) {
	runBrowser(t, "local-full")
}

func TestBrowserHostCollector(t *testing.T) {
	runBrowser(t, "host-collector")
}

// Substitute the host daemon only. Exercise the actual worker, authorization
// ledger, Full frame adapter, receipt and roster in a browser.
func browserCapture() server.HostCapture {
	var sampler lite.HostSampler
	var i uint64
	return func(ctx context.Context, id string, ns protocol.NamespaceBinding) (*protocol.TelemetryBatch, error) {
		i++
		collect := func(context.Context) (protocol.NodeSnapshot, error) {
			return lite.ParseStatus([]byte(`{"BackendState":"Running","Self":{"ID":"srv-observer","HostName":"receiver-demo","OS":"linux","TailscaleIPs":["100.64.0.2"]},"Peer":{"p":{"ID":"node-win","HostName":"studio-windows","Active":true,"CurAddr":"[2001:db8::a]:1250"}}}`), ns.TailnetID)
		}
		core := func(context.Context) (full.Frame, error) {
			paths := map[protocol.PathType]protocol.PathCounters{}
			for _, path := range protocol.CorePaths() {
				paths[path] = protocol.PathCounters{}
			}
			paths[protocol.PathTypeDirectIPv6] = protocol.PathCounters{TxBytes: i * 2048, RxBytes: i * 1024, TxPackets: i * 4, RxPackets: i * 2}
			return full.Frame{Revision: ingest.FullRevision, Self: ns.LocalNodeID, Source: browserCore, Peers: map[string]protocol.CorePeer{
				"node-win": {Generation: 1, Selected: protocol.PathTypeDirectIPv6, Paths: paths},
			}}, nil
		}
		if !ingest.FullCollector(id) {
			core = nil
		}
		return sampler.Capture(ctx, id, ns, collect, core)
	}
}

// Only the local installer is simulated. No system socket, host account,
// process or VPN is touched by browser tests.
type browserInstaller struct {
	offers   atomic.Int32
	requests atomic.Int32
}

const browserOffer = "1abc1abc1abc1abc1abc1abc1abc1abc"

func (b *browserInstaller) Inspect(context.Context) server.LocalFullStatus {
	if b.requests.Load() > 0 {
		return server.LocalFullStatus{State: "installed"}
	}
	if b.offers.Add(1) == 1 {
		return server.LocalFullStatus{State: "unarmed"}
	}
	return server.LocalFullStatus{State: "ready", Offer: browserOffer}
}

func (b *browserInstaller) Prepare(_ context.Context, id string) error {
	if id != browserOffer || b.requests.Add(1) != 1 {
		return errors.New("invalid synthetic install request")
	}
	return nil
}

func runBrowser(t *testing.T, suite string) {
	t.Helper()
	preferences := suite == "preferences"
	localFull := suite == "local-full"
	localCapture := suite == "host-collector"
	inst := new(browserInstaller)
	setupCtx, finishSetup := context.WithTimeout(t.Context(), 2*time.Minute)
	defer finishSetup()
	dir := t.TempDir()
	ts := httptest.NewUnstartedServer(nil)
	defer ts.Close()
	ip, port, err := net.SplitHostPort(ts.Listener.Addr().String())
	if err != nil || !net.ParseIP(ip).IsLoopback() {
		t.Fatal("loopback test listener required")
	}
	origin := "http://observer.test:" + port
	ns := protocol.NamespaceBinding{ServerURL: origin, ServerNodeID: "srv-observer", LocalNodeID: "node-win", InstanceID: "lite-desktop",
		TailnetID: "lab", Channel: protocol.TransportModeSchemeATailnetHTTP}
	writerKey := rand.Text()
	cfg := server.PrivateConfig{Namespace: ns, AgentID: "agent-test", ReaderNodeID: ns.LocalNodeID,
		AgentDigest: sha256.Sum256([]byte(writerKey)), ReaderDigest: sha256.Sum256([]byte(rand.Text())),
		WhoIs: func(_ context.Context, remote string) (string, error) {
			addr, _, err := net.SplitHostPort(remote)
			if err != nil || (addr != ip && addr != browserWriterIP) {
				return "", errors.New("not test browser")
			}
			return ns.LocalNodeID, nil
		}}
	var limits storage.DiskLimits
	if preferences {
		limits = storage.DiskLimits{DatabaseMiB: 256, WALMiB: 16}
	}
	db, err := storage.OpenWithLimits(setupCtx, filepath.Join(dir, "private.sqlite"), limits)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	if preferences {
		worker, stop := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			db.MaintainHistory(worker, func() { t.Error("history maintenance failed") })
		}()
		defer func() { stop(); <-done }()
	}
	accounts, err := storage.OpenWebAuth(setupCtx, filepath.Join(dir, "web.sqlite"), server.WebScope(cfg))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := accounts.Close(); err != nil {
			t.Error(err)
		}
	}()
	access, err := storage.OpenCollectorAccess(setupCtx, filepath.Join(dir, "collectors.sqlite"), server.WebScope(cfg))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := access.Close(); err != nil {
			t.Error(err)
		}
	}()
	cfg.Collectors = access
	// Exercise host mode in the preferences fixture and the original
	// standalone mode in the full dashboard suite.
	cfg.HostServer = preferences || localCapture
	if localCapture {
		cfg.HostCollector = server.NewHostCollector(browserCapture())
	}
	if localFull || preferences {
		cfg.LocalFull = inst
	}
	if localFull {
		meter, err := storage.OpenRelayUsage(setupCtx, filepath.Join(dir, "relay-usage.sqlite"), server.WebScope(cfg))
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := meter.Close(); err != nil {
				t.Error(err)
			}
		}()
		cfg.RelayUsage = meter
		cfg.DERP = browserRelays(t, setupCtx, meter)
	}
	cfg.ServerIP = "100.64.0.2"
	var alertLog *storage.AlertLog
	if suite == "alerts" {
		journal, e := storage.OpenAlertLog(setupCtx, filepath.Join(dir, "alerts.sqlite"), server.WebScope(cfg))
		if e != nil {
			t.Fatal(e)
		}
		defer func() {
			if e := journal.Close(); e != nil {
				t.Error(e)
			}
		}()
		alertLog = journal
		cfg.Alerts = server.NewAlertCenter(journal, nil)
	}
	digest := sha256.Sum256([]byte(rand.Text()))
	extra, second := ingest.CollectorIdentity(ns, "node-02", digest)
	if state, err := access.Request(setupCtx, ns, "node-02", digest, time.Now()); err != nil || state != "pending" {
		t.Fatal("missing synthetic request")
	}
	// A verified applicant outside the current source's peer list must be
	// distinguishable by stable ID and independently deniable.
	otherDigest := sha256.Sum256([]byte(rand.Text()))
	rejected, _ := ingest.CollectorIdentity(ns, "outside-view", otherDigest)
	if state, err := access.Request(setupCtx, ns, "outside-view", otherDigest, time.Now()); err != nil || state != "pending" {
		t.Fatal("missing second synthetic request")
	}
	var oldGrant, nextGrant, oldSwap, newSwap string
	if localCapture {
		// Reproduce the handover from a signed-in writer to a separate service.
		// No report is needed for the previous grant to block the replacement.
		newFull := func(node string) (string, protocol.NamespaceBinding) {
			d := sha256.Sum256([]byte(rand.Text()))
			id, source := ingest.WriterIdentity(ns, node, d, true)
			if state, err := access.RequestWriter(setupCtx, ns, node, d, time.Now(), true); err != nil || state != "pending" {
				t.Fatal("background application missing")
			}
			return id, source
		}
		oldGrant, _ = newFull("full-handoff")
		if access.Decide(setupCtx, oldGrant, "approve", time.Now()) != nil {
			t.Fatal("old background grant")
		}
		nextGrant, _ = newFull("full-handoff")
		if nextGrant == oldGrant || !errors.Is(access.Decide(setupCtx, nextGrant, "approve", time.Now()), storage.ErrConflict) {
			t.Fatal("overlapping same-mode grants allowed")
		}
		var swapNS protocol.NamespaceBinding
		oldSwap, swapNS = newFull("full-swap")
		if err := access.Decide(setupCtx, oldSwap, "approve", time.Now()); err != nil {
			t.Fatal(err)
		}
		seedCore(t, db, oldSwap, swapNS, ns.LocalNodeID)
		newSwap, _ = newFull("full-swap")
	}
	assets, err := web.Assets()
	if err != nil {
		t.Fatal(err)
	}
	handler, err := server.NewPrivateDashboard(db, cfg, accounts, assets)
	if err != nil {
		t.Fatal(err)
	}
	// Measure only the synthetic entry point. A page.goto timeout by itself
	// cannot distinguish an unaccepted TCP connection from a slow handler.
	// No URLs, bodies, headers, identifiers or caller addresses are logged.
	var accepted, reached, returned atomic.Bool
	ts.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			accepted.Store(true)
		}
	}
	ts.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/" {
			reached.Store(true)
			defer returned.Store(true)
		}
		handler.ServeHTTP(w, r)
	})
	defer func() {
		if !t.Failed() {
			return
		}
		switch {
		case returned.Load():
			t.Log("browser fixture: entry handler returned")
		case reached.Load():
			t.Log("browser fixture: entry handler reached")
		case accepted.Load():
			t.Log("browser fixture: connection accepted without entry")
		default:
			t.Log("browser fixture: no connection accepted")
		}
	}()
	ts.Start()
	if localCapture {
		live, stop := context.WithCancel(t.Context())
		drained := make(chan struct{})
		go func() { defer close(drained); server.RunHostCollector(live, cfg, db, accounts) }()
		defer func() { stop(); <-drained }()
	}
	start := time.Now().UTC().Truncate(time.Second).Add(-24 * time.Hour)
	if !localFull {
		seedBrowser(t, setupCtx, db, cfg, start, 0, nil)
	}
	if cfg.Alerts != nil {
		live, stop := context.WithCancel(t.Context())
		drained := make(chan struct{})
		go func() { defer close(drained); cfg.Alerts.Run(live) }()
		defer func() { stop(); <-drained }()
	}
	finishSetup()

	// Seeding a full day of SQLite history under -race takes tens of seconds.
	// Start the browser deadline at launch. Its budget includes the real
	// Retry-After wait. The outer go test deadline still covers both phases.
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	fingerprint := filepath.Join(dir, "browser.fingerprint")
	pattern, results := "(dashboard|origin)\\.spec\\.mjs$", "test-results/dashboard"
	if preferences {
		pattern, results = "preferences\\.spec\\.mjs$", "test-results/preferences"
	} else if localFull {
		pattern, results = "local-full\\.spec\\.mjs$", "test-results/local-full"
	} else if localCapture {
		pattern, results = "host-collector\\.spec\\.mjs$", "test-results/host-collector"
	} else if suite == "alerts" {
		pattern, results = "alerts\\.spec\\.mjs$", "test-results/alerts"
	}
	cmd := exec.CommandContext(ctx, "node", "node_modules/@playwright/test/cli.js", "test", "--workers=1", "--reporter=line", "--output="+results, pattern)
	cmd.Env = append(os.Environ(), "OBSERVER_TEST_ORIGIN="+origin, "OBSERVER_TEST_FINGERPRINT="+fingerprint)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	poll := time.NewTicker(100 * time.Millisecond)
	defer poll.Stop()
	var exchange *browserExchange
	if preferences {
		// These requests go directly into the handler. Match the simulated
		// Tailnet peer to the writer's binding, never the loopback browser.
		exchange = &browserExchange{handler: ts.Config.Handler, remote: net.JoinHostPort(browserWriterIP, port), key: writerKey}
	}
	approved := false
	reported := false
	fullRequested, fullReported := false, false
	fullDigest := sha256.Sum256([]byte(rand.Text()))
	fullID, fullNS := ingest.WriterIdentity(ns, "node-02", fullDigest, true)
	embeddedRequested, embeddedReported := false, false
	var resumeFull func()
	resumed := false
	embeddedDigest := sha256.Sum256([]byte(rand.Text()))
	embeddedID, embeddedNS := ingest.IdentityForMode(ns, second.LocalNodeID, embeddedDigest, protocol.AgentModeEmbedded)
	for {
		select {
		case err := <-done:
			if ctx.Err() != nil {
				t.Fatalf("browser execution did not finish: %v", ctx.Err())
			}
			if localCapture {
				if err != nil || !approved {
					t.Fatalf("host collection browser check incomplete: %v", err)
				}
				grants, err := access.List(ctx, time.Now(), true)
				if err != nil {
					t.Fatal(err)
				}
				var revoked int
				var handedOff, replaced, swappedOut, swappedIn bool
				for _, g := range grants {
					if g.AgentID == oldSwap && g.State == "revoked" {
						swappedOut = true
					}
					if g.AgentID == newSwap && g.State == "active" {
						swappedIn = true
					}
					if g.AgentID == oldGrant && g.State == "revoked" {
						handedOff = true
					}
					if g.AgentID == nextGrant && g.State == "active" {
						replaced = true
					}
					if g.NodeID == ns.ServerNodeID {
						if g.State != "revoked" || db.CheckRegistration(ctx, g.AgentID, g.InstanceID, g.NodeID, ns.TailnetID) != nil {
							t.Fatal("missing durable local registration or revocation")
						}
						revoked++
					}
				}
				if revoked != 2 {
					t.Fatal("expected two revoked local modes")
				}
				if !handedOff || !replaced {
					t.Fatal("separate approval after explicit handover was not persisted")
				}
				if !swappedOut || !swappedIn {
					t.Fatal("explicit grant replacement was not persisted")
				}
				return
			}
			if alertLog != nil {
				if err != nil || !approved {
					t.Fatalf("alert browser check incomplete: %v", err)
				}
				current, err := alertLog.Read(ctx)
				if err != nil || current.Revision != 2 || current.Policy.DERPSeconds != 45 || len(current.Policy.Watch) != 1 ||
					len(current.Open) != 2 || current.Open[0].Ack == 0 && current.Open[1].Ack == 0 ||
					current.Open[0].MutedUntil == 0 && current.Open[1].MutedUntil == 0 || current.EnabledFor != "" {
					t.Fatal("expected an acknowledgement, mute and local policy change")
				}
				return
			}
			if localFull {
				if err != nil || !approved || inst.requests.Load() != 1 {
					t.Fatalf("local installation browser check incomplete: %v", err)
				}
				return
			}
			if preferences {
				if err != nil || !approved || !resumed || inst.requests.Load() != 0 {
					t.Fatalf("settings browser check incomplete: %v", err)
				}
				if v, err := accounts.ReportSeconds(ctx); err != nil || v != 10 {
					t.Fatal("changed interval was not saved")
				}
				if names, err := accounts.Readers(ctx); err != nil || len(names) != 1 || names[0] != "auditor" {
					t.Fatal("reader was not saved")
				}
				return
			}
			if err != nil || !approved || !reported || !fullReported || !embeddedReported || !resumed {
				t.Fatalf("browser check incomplete: %v", err)
			}
			if err := access.Check(ctx, extra, second.InstanceID, second.LocalNodeID, digest); !errors.Is(err, storage.ErrCollectorDenied) {
				t.Fatal("browser did not revoke collector")
			}
			grants, err := access.List(ctx, time.Now(), true)
			if err != nil || len(grants) != 5 {
				t.Fatal("incomplete browser decision audit")
			}
			states := map[string]string{}
			for _, grant := range grants {
				states[grant.AgentID] = grant.State
			}
			if states[cfg.AgentID] != "revoked" || states[rejected] != "denied" || states[extra] != "revoked" || states[fullID] != "revoked" || states[embeddedID] != "revoked" {
				t.Fatal("browser decision applied to wrong request")
			}
			if _, err := access.Request(ctx, ns, "outside-view", otherDigest, time.Now()); !errors.Is(err, storage.ErrCollectorDenied) {
				t.Fatal("denied request became valid again")
			}
			return
		case <-poll.C:
			if approved && preferences && !resumed {
				if _, err := os.Stat(fingerprint + ".exchange"); err == nil {
					seedBrowser(t, ctx, db, cfg, start, 2, exchange)
					resumed = true
				} else if !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
			}
			if embeddedReported && !resumed {
				if _, err := os.Stat(fingerprint + ".resume"); err == nil {
					if err := access.Check(ctx, embeddedID, embeddedNS.InstanceID, embeddedNS.LocalNodeID, embeddedDigest); !errors.Is(err, storage.ErrCollectorDenied) {
						t.Fatal("Embedded access remained active")
					}
					if err := access.Check(ctx, fullID, fullNS.InstanceID, fullNS.LocalNodeID, fullDigest); err != nil || resumeFull == nil {
						t.Fatal("Embedded revocation invalidated Full")
					}
					resumeFull()
					seedBrowser(t, ctx, db, cfg, start, 2, nil)
					resumed = true
				} else if !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
			}
			if fullReported && !embeddedRequested {
				if _, err := os.Stat(fingerprint + ".embedded"); err == nil {
					if state, err := access.RequestMode(ctx, ns, second.LocalNodeID, embeddedDigest, time.Now(), protocol.AgentModeEmbedded); err != nil || state != "pending" {
						t.Fatal("missing synthetic Embedded request", err)
					}
					embeddedRequested = true
				} else if !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
			}
			if embeddedRequested && !embeddedReported {
				if err := access.Check(ctx, embeddedID, embeddedNS.InstanceID, embeddedNS.LocalNodeID, embeddedDigest); err == nil {
					seedCore(t, db, embeddedID, embeddedNS, ns.LocalNodeID)
					embeddedReported = true
				} else if !errors.Is(err, storage.ErrCollectorDenied) {
					t.Fatal(err)
				}
			}
			if reported && !fullRequested {
				if _, err := os.Stat(fingerprint + ".full"); err == nil {
					if state, err := access.RequestWriter(ctx, ns, second.LocalNodeID, fullDigest, time.Now(), true); err != nil || state != "pending" {
						t.Fatal("missing synthetic Full request", err)
					}
					fullRequested = true
				} else if !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
			}
			if fullRequested && !fullReported {
				if err := access.Check(ctx, fullID, fullNS.InstanceID, fullNS.LocalNodeID, fullDigest); err == nil {
					resumeFull = seedCore(t, db, fullID, fullNS, ns.LocalNodeID)
					fullReported = true
				} else if !errors.Is(err, storage.ErrCollectorDenied) {
					t.Fatal(err)
				}
			}
			if approved && !reported {
				if err := access.Check(ctx, extra, second.InstanceID, second.LocalNodeID, digest); err == nil {
					seedReverse(t, db, extra, second, ns.LocalNodeID)
					reported = true
				} else if !errors.Is(err, storage.ErrCollectorDenied) {
					t.Fatal(err)
				}
			}
			if approved {
				continue
			}
			raw, err := os.ReadFile(fingerprint)
			if errors.Is(err, os.ErrNotExist) || len(raw) == 0 {
				continue
			}
			if _, decodeErr := hex.DecodeString(string(raw)); err != nil || decodeErr != nil || len(raw) != 32 {
				t.Fatal("invalid setup fingerprint")
			}
			if !localFull {
				seedBrowser(t, ctx, db, cfg, start, 1, exchange)
			}
			if err := accounts.AuthorizeBrowser(ctx, strings.ToLower(string(raw)), time.Now()); err != nil {
				t.Fatal(err)
			}
			approved = true
		}
	}
}

const browserWriterIP = "100.64.0.1"
const browserCore = "mc-12341234123412341234123412341234"

func seedReverse(t *testing.T, db *storage.Store, id string, ns protocol.NamespaceBinding, peer string) {
	t.Helper()
	binding := protocol.TailnetBinding{NodeID: ns.LocalNodeID, TailnetID: ns.TailnetID, ControlURL: "https://controlplane.tailscale.com", TailnetIPv4: "100.64.0.3"}
	if err := db.Register(t.Context(), id, ns.InstanceID, binding); err != nil {
		t.Fatal(err)
	}
	caps := protocol.Capabilities{CanReadPathKind: true}
	at := time.Now().UTC().Add(-time.Second)
	b := &protocol.TelemetryBatch{SchemaVersion: 1, BatchID: "second-frame", BootID: "boot", SentAt: at, TargetNamespaceKey: ns.Key(),
		IdempotencyKey: protocol.IdempotencyKey{AgentID: id, InstanceID: ns.InstanceID, SessionID: "test", Sequence: 1},
		Node: protocol.NodeSnapshot{Binding: binding, Hostname: "design-mac", OS: "linux", CoreRef: browserCore, AgentMode: protocol.AgentModeLite, Presence: protocol.NodePresence{MachineName: "design-mac", Online: new(true)},
			Lifecycle: protocol.LifecycleRunning, Reporting: protocol.ReportingUnknown, Capabilities: caps, ProbeMode: protocol.ProbeModePassive,
			Peers: []protocol.PeerLinkSample{{PeerNodeID: peer, Presence: protocol.NodePresence{MachineName: "studio-windows", Online: new(true)},
				Activity: protocol.ActivityActive, PathType: protocol.PathTypePeerRelay, Source: protocol.SourceObserved, Observed: true, Confidence: protocol.ConfidenceMedium, LastSeenAt: at}},
			LatestDiagnostic: &protocol.DiagnosticSnapshot{NodeID: binding.NodeID, BootID: "boot", SnapshotID: "second-frame", Capabilities: caps, CapturedAt: at, TransportMode: ns.Channel,
				OfflineCacheStatus: protocol.OfflineCacheEmpty, Lifecycle: protocol.LifecycleRunning, Reporting: protocol.ReportingUnknown}}}
	if !ingest.ValidBatchForChannel(b, ns.Channel) {
		t.Fatal("invalid second synthetic sample")
	}
	if _, err := db.Ingest(t.Context(), b); err != nil {
		t.Fatal(err)
	}
}

func seedCore(t *testing.T, db *storage.Store, id string, ns protocol.NamespaceBinding, peer string) func() {
	t.Helper()
	binding := protocol.TailnetBinding{NodeID: ns.LocalNodeID, TailnetID: ns.TailnetID, ControlURL: "https://controlplane.tailscale.com", TailnetIPv4: "100.64.0.3"}
	if err := db.Register(t.Context(), id, ns.InstanceID, binding); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Add(-61 * time.Second)
	cursor := full.Cursor{IncludePassive: true, IncludeRelays: ingest.FullCollector(id)}
	save := func(i int, at time.Time) {
		t.Helper()
		bid := fmt.Sprintf("full-frame-%d", i)
		b := &protocol.TelemetryBatch{SchemaVersion: 1, BatchID: bid, BootID: "boot", SentAt: at, TargetNamespaceKey: ns.Key(),
			IdempotencyKey: protocol.IdempotencyKey{AgentID: id, InstanceID: ns.InstanceID, SessionID: "session", Sequence: uint64(1 + i)},
			Node: protocol.NodeSnapshot{Binding: binding, Hostname: "design-mac", OS: "linux", AgentMode: protocol.AgentModeLite, Presence: protocol.NodePresence{MachineName: "design-mac", Online: new(true)},
				Lifecycle: protocol.LifecycleRunning, Reporting: protocol.ReportingUnknown, ProbeMode: protocol.ProbeModePassive,
				Peers: []protocol.PeerLinkSample{{PeerNodeID: peer, Presence: protocol.NodePresence{MachineName: "studio-windows", Online: new(true)}, Activity: protocol.ActivityActive}},
				LatestDiagnostic: &protocol.DiagnosticSnapshot{NodeID: binding.NodeID, BootID: "boot", SnapshotID: bid, CapturedAt: at, TransportMode: ns.Channel, MonotonicOffsetNS: (at.Sub(start) + 30*time.Second).Nanoseconds(),
					OfflineCacheStatus: protocol.OfflineCacheEmpty, Lifecycle: protocol.LifecycleRunning, Reporting: protocol.ReportingUnknown}}}
		counts := map[protocol.PathType]protocol.PathCounters{
			protocol.PathTypeDirectIPv4: {TxBytes: uint64(i) * 512, TxPackets: uint64(i) * 4},
			protocol.PathTypeDirectIPv6: {}, protocol.PathTypePeerRelay: {},
			protocol.PathTypeDERP: {RxBytes: uint64(i) * 65536, RxPackets: uint64(i) * 64},
		}
		f := full.Frame{Revision: ingest.FullRevision, Self: binding.NodeID, Source: browserCore}
		if ingest.FullCollector(id) {
			f.Quality = map[string]full.Reading{peer: {Received: uint64(i * 99), Missing: uint64(i), Pongs: uint64((i + 1) * 3), Path: protocol.PathTypeDirectIPv4, RTTUS: []uint32{12300, 16800, 14100}}}
		}
		if ingest.EmbeddedCollector(id) {
			f.Revision = ingest.EmbeddedRevision
			f.Source = "mc-56785678567856785678567856785678"
			f.Dials = &full.DialCounts{Total: uint64(12 + i), Failed: 3}
			counts[protocol.PathTypeDirectIPv4] = protocol.PathCounters{TxBytes: uint64(i) * 1280, TxPackets: uint64(i) * 2}
			counts[protocol.PathTypeDERP] = protocol.PathCounters{RxBytes: uint64(i) * 16384, RxPackets: uint64(i) * 16}
			b.BatchID = fmt.Sprintf("embedded-frame-%d", i)
			b.Node.LatestDiagnostic.SnapshotID = b.BatchID
		}
		path := protocol.PathTypeDirectIPv4
		if i > 0 {
			path = protocol.PathTypeDERP
			f.Cursor = 1
		}
		if i == 1 || i == 2 {
			f.Events = []full.Change{{Peer: peer, Sequence: 1, At: start.Add(25 * time.Second), AgeNS: int64(at.Sub(start.Add(25 * time.Second))), Previous: protocol.PathTypeDirectIPv4, Current: protocol.PathTypeDERP}}
		}
		var relay, version string
		if ingest.FullCollector(id) {
			version = "v1.3.0-beta.2"
			if path == protocol.PathTypeDERP {
				relay = "lab/2c"
			}
			if len(f.Events) > 0 {
				f.Events[0].CurrentRelay = "lab/1b"
			}
		}
		f.Peers = map[string]protocol.CorePeer{peer: {Selected: path, Generation: 1, Paths: counts, RelayName: relay}}
		if err := cursor.Attach(b, f); err != nil {
			t.Fatal(err)
		}
		if ingest.EmbeddedCollector(id) && i == 2 {
			seedProbeHistory(t, b, peer)
		}
		var health *protocol.QueueHealth
		if version != "" {
			health = &protocol.QueueHealth{Pending: 3, Discarded: 0, SampleFailures: 7}
		}
		if _, _, err := db.IngestWithClientHealth(t.Context(), b, version, health); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 3 {
		save(i, start.Add(time.Duration(i)*30*time.Second))
	}
	return func() { save(3, time.Now().UTC()) }
}

func seedProbeHistory(t *testing.T, b *protocol.TelemetryBatch, peer string) {
	t.Helper()
	n, k := &b.Node, &b.IdempotencyKey
	n.ProbeMode = protocol.ProbeModeAdaptive
	n.Capabilities.CanRunActiveRTTProbe = true
	d := n.LatestDiagnostic
	d.Capabilities = n.Capabilities
	if len(b.Events) != 0 {
		t.Fatal("browser probe fixture collided with a path change")
	}
	for i, outcome := range []string{ingest.ProbeTimeout, ingest.ProbeReceived} {
		if i > 0 {
			k.Sequence++
		}
		age := time.Duration(5-i*4) * time.Second
		e := protocol.Event{
			SchemaVersion: b.SchemaVersion, AgentID: k.AgentID, InstanceID: k.InstanceID, SessionID: k.SessionID, Sequence: k.Sequence,
			TailnetID: n.Binding.TailnetID, SourceNodeID: n.Binding.NodeID, TargetNodeID: peer, CounterSourceID: n.Core.SourceID,
			ObservedAt: d.CapturedAt.Add(-age), MonotonicOffsetNS: d.MonotonicOffsetNS - age.Nanoseconds(), Event: protocol.EventProbeCompleted,
			Severity: protocol.SeverityInfo, Source: protocol.SourceProbed, Confidence: protocol.ConfidenceHigh, ReasonCode: ingest.ProbeReasonDERP,
			Attributes: map[string]string{"method": "disco", "attempt": fmt.Sprint(i + 1), "hourly_session": "3", "path": string(protocol.PathTypeUnknown), "outcome": outcome},
		}
		if outcome == ingest.ProbeReceived {
			ms := 17.25
			e.RTTMs = &ms
			e.Attributes["path"] = string(protocol.PathTypeDirectIPv4)
		}
		b.Events = append(b.Events, e)
	}
	if !ingest.ValidBatchForChannel(b, d.TransportMode) {
		t.Fatal("invalid Embedded browser diagnostic batch")
	}
}

// The preferences suite submits two real private batches to the same
// dashboard handler as the browser. Only the synthetic sender's clock is
// offset. The test never injects an estimated offset into the response.
type browserExchange struct {
	handler     http.Handler
	remote, key string
	receipt     *protocol.ClockReceipt
}

func senderTime() time.Time { return time.Now().UTC().Add(-2 * time.Second) }

func (x *browserExchange) send(t *testing.T, ctx context.Context, ns protocol.NamespaceBinding, batch *protocol.TelemetryBatch, q protocol.QueueHealth) {
	t.Helper()
	batch.SentAt = senderTime()
	batch.ClockExchange = &protocol.ClockExchangeWire{T1: batch.SentAt}
	data, err := protocol.EncodeBatchJSON(batch)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, ns.ServerURL+"/api/v1/telemetry/batch", bytes.NewReader(data))
	req.RemoteAddr = x.remote
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+x.key)
	req.Header.Set(protocol.ClientVersionHeader, "25d")
	req.Header.Set(protocol.QueueHealthHeader, q.HeaderValue())
	if x.receipt != nil {
		req.Header.Set(protocol.ClockReceiptHeader, x.receipt.HeaderValue())
	}
	w := httptest.NewRecorder()
	x.handler.ServeHTTP(w, req)
	t4 := senderTime()
	var ack protocol.BatchAck
	if w.Code != http.StatusOK || w.Header().Get(protocol.ServerVersionHeader) == "" || json.Unmarshal(w.Body.Bytes(), &ack) != nil ||
		ack.IdempotencyKey != batch.IdempotencyKey || ack.BatchID != batch.BatchID || ack.ClockExchange == nil ||
		!ack.ClockExchange.T1.Equal(batch.SentAt) || ack.QuarantinedCount != 0 || ack.ConflictCount != 0 {
		t.Fatalf("missing private browser exchange, status %d", w.Code)
	}
	x.receipt = &protocol.ClockReceipt{Sequence: batch.IdempotencyKey.Sequence, T1: batch.SentAt, T4: t4}
}

func seedBrowser(t *testing.T, ctx context.Context, db *storage.Store, cfg server.PrivateConfig, start time.Time, liveSequence int, exchange *browserExchange) {
	t.Helper()
	now := time.Now().UTC()
	if exchange != nil {
		now = senderTime()
	}
	ns := cfg.Namespace
	binding := protocol.TailnetBinding{NodeID: ns.LocalNodeID, TailnetID: ns.TailnetID,
		ControlURL: "https://controlplane.tailscale.com", TailnetIPv4: browserWriterIP}
	if err := db.Register(ctx, cfg.AgentID, ns.InstanceID, binding); err != nil {
		t.Fatal(err)
	}
	caps := protocol.Capabilities{CanReadPathKind: true}
	batch := &protocol.TelemetryBatch{SchemaVersion: 1, BatchID: "snapshot", BootID: "boot", SentAt: now, TargetNamespaceKey: ns.Key(),
		IdempotencyKey: protocol.IdempotencyKey{AgentID: cfg.AgentID, InstanceID: ns.InstanceID, SessionID: "test", Sequence: 1},
		Node: protocol.NodeSnapshot{Binding: binding, Hostname: "DESKTOP-LAB", OS: "Windows", AgentMode: protocol.AgentModeLite,
			Presence:  protocol.NodePresence{MachineName: "studio-windows", Online: new(true), KeyExpiry: now.Add(30 * 24 * time.Hour)},
			Lifecycle: protocol.LifecycleRunning, Reporting: protocol.ReportingUnknown, Capabilities: caps, ProbeMode: protocol.ProbeModePassive,
			LatestDiagnostic: &protocol.DiagnosticSnapshot{NodeID: binding.NodeID, BootID: "boot", SnapshotID: "snapshot",
				Capabilities: caps, CapturedAt: now, TransportMode: ns.Channel, OfflineCacheStatus: protocol.OfflineCacheEmpty,
				Lifecycle: protocol.LifecycleRunning, Reporting: protocol.ReportingUnknown}}}
	names := []string{"observer-lab", "design-mac", "home-nas", "office-laptop", "backup-mini", "dev-linux",
		"build-server", "tablet", "workstation", "reading-room", "notebook-1", "notebook-2", "media-pc",
		"travel-phone", "living-room", "work-laptop", "test-vm", "remote-desktop", "archive-nas", "old-notebook"}
	for i, name := range names {
		peer := protocol.PeerLinkSample{PeerNodeID: fmt.Sprintf("node-%02d", i+1), PeerTailnetIPs: []string{fmt.Sprintf("100.64.0.%d", i+2)},
			Presence: protocol.NodePresence{MachineName: name, Online: new(i < 10), KeyExpiry: now.Add(60 * 24 * time.Hour)},
			PathType: protocol.PathTypeUnknown, Activity: protocol.ActivityIdle, Source: protocol.SourceUnknown, Confidence: protocol.ConfidenceUnknown}
		if i == 10 || i == 19 {
			peer.Presence.KeyExpired = true
			peer.Presence.KeyExpiry = now.Add(-24 * time.Hour)
			peer.Activity = protocol.ActivityUnknown
		}
		if i == 18 {
			peer.Presence.Online = nil
			peer.Presence.KeyExpiry = time.Time{}
		}
		if i == 0 {
			peer.PeerNodeID = ns.ServerNodeID
		}
		if i < 9 {
			peer.Activity = protocol.ActivityActive
			if i < 7 {
				peer.PathType = protocol.PathTypeDirectIPv4
				if i == 5 {
					peer.PathType = protocol.PathTypeDirectIPv6
				}
				if i == 6 {
					peer.PathType = protocol.PathTypePeerRelay
				}
				peer.LastSeenAt = now
				peer.Observed = true
				peer.Source, peer.Confidence = protocol.SourceObserved, protocol.ConfidenceMedium
			}
		}
		batch.Node.Peers = append(batch.Node.Peers, peer)
	}
	save := func(at time.Time, index int) {
		t.Helper()
		batch.BatchID = fmt.Sprintf("capture-%d", index)
		batch.IdempotencyKey.Sequence = uint64(index + 1)
		batch.SentAt = at
		d := batch.Node.LatestDiagnostic
		d.CapturedAt, d.MonotonicOffsetNS, d.SnapshotID = at, at.Sub(start).Nanoseconds(), batch.BatchID
		if !ingest.ValidBatchForChannel(batch, ns.Channel) {
			t.Fatal("invalid browser history fixture")
		}
		if cfg.HostServer && liveSequence > 0 {
			health := &protocol.QueueHealth{Pending: 4294967295, Discarded: 1, SampleFailures: 0}
			if exchange != nil {
				exchange.send(t, ctx, ns, batch, *health)
				return
			}
			if _, _, err := db.IngestWithClientHealth(ctx, batch, "25d", health); err != nil {
				t.Fatal(err)
			}
			return
		}
		if _, err := db.Ingest(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}
	// A separate synthetic day for the monitor and one business direction.
	// All other peers appear only in the current, full 20-peer snapshot.
	const perHour = 120
	if liveSequence > 0 {
		save(now, 24*perHour+liveSequence-1)
		return
	}
	batch.Node.Peers = batch.Node.Peers[:2]
	active := batch.Node.Peers[1]
	for i := range 24 * perHour {
		if i >= 11*perHour+45 && i < 12*perHour+15 {
			continue
		}
		at := start.Add(time.Duration(i) * 30 * time.Second)
		batch.Node.Peers[0].LastSeenAt = at
		p := active
		p.LastSeenAt = at
		h, m := i/perHour, i%perHour
		switch {
		case h == 2 || h == 3 || (h == 4 && m < 35) || (h == 18 && m > 70):
			p = protocol.PeerLinkSample{PeerNodeID: active.PeerNodeID, Activity: protocol.ActivityIdle, PathType: protocol.PathTypeUnknown, Source: protocol.SourceUnknown, Confidence: protocol.ConfidenceUnknown}
		case (h == 6 && m < 32) || (h == 8 && m > 80) || (h == 14 && m > 47) || (h == 23 && m >= 44 && m < 64):
			p.PathType = protocol.PathTypePeerRelay
		case h == 9 || h == 10 || h == 15 || h == 16 || (h == 23 && m < 44):
			p.PathType = protocol.PathTypeDirectIPv6
		}
		batch.Node.Peers[1] = p
		save(at, i)
	}
}
