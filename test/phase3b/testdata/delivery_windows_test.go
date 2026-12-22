//go:build windows && integration && androidapp && ts_omit_logtail && observer_delivery

// D04 / D07 / T39 / T40 / T66 / T73 / T79. Test-only credentials and
// private receiver. No external control plane, account, subscription or
// system VPN participates in this control.
package mobileapp_test

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/derp/derpserver"
	"tailscale.com/ipn/store/mem"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/key"
	"tailscale.com/types/logger"
)

func TestMobileStagedDelivery(t *testing.T)        { runDelivery(t, nil, false) }
func TestMobileAndroidDelivery(t *testing.T)       { runDelivery(t, prepareUSBCore(t, true), false) }
func TestMobileStagedDirectDelivery(t *testing.T)  { runDelivery(t, nil, true) }
func TestMobileAndroidDirectDelivery(t *testing.T) { runDelivery(t, prepareUSBCore(t, true), true) }

type labPeer struct {
	server *tsnet.Server
	ip     netip.Addr
	id     string
}

func startLabPeer(t *testing.T, ctx context.Context, control, name string) labPeer {
	t.Helper()
	s := &tsnet.Server{ControlURL: control, Hostname: name, Dir: t.TempDir(), Store: new(mem.Store), Ephemeral: true, Logf: logger.Discard, UserLogf: logger.Discard}
	t.Cleanup(func() {
		if s.Close() != nil {
			t.Error("close test peer")
		}
	})
	boot, stop := context.WithTimeout(ctx, 35*time.Second)
	defer stop()
	st, err := s.Up(boot)
	v4, _ := s.TailscaleIPs()
	if err != nil || st == nil || st.Self == nil || st.Self.ID == "" || st.BackendState != "Running" || !v4.Is4() || !protocol.IsTailnetIP(v4) {
		t.Fatal("local peer startup")
	}
	return labPeer{s, v4, string(st.Self.ID)}
}

func (p labPeer) identify(t *testing.T, phone string) func(context.Context, string) (string, error) {
	t.Helper()
	lc, err := p.server.LocalClient()
	if err != nil {
		t.Fatal("test peer local client")
	}
	return func(parent context.Context, remote string) (string, error) {
		ctx, cancel := context.WithTimeout(parent, 4*time.Second)
		defer cancel()
		who, err := lc.WhoIs(ctx, remote)
		if err != nil || who == nil || who.Node == nil || string(who.Node.StableID) != phone {
			return "", errors.New("unexpected sender")
		}
		return phone, nil
	}
}

// Both real test receivers use their own token, grant database, snapshot
// store and node. Only the private pipe hands a credential to the core.
type deliveryTarget struct {
	ns  protocol.NamespaceBinding
	db  *storage.Store
	lab *deliveryLab
}

func startDeliveryTarget(t *testing.T, ctx context.Context, receiver labPeer, phone string, direct bool, send func(role, value, ref string) error) deliveryTarget {
	t.Helper()
	ns := protocol.NamespaceBinding{ServerURL: "http://" + receiver.ip.String() + ":8080", ServerNodeID: receiver.id, TailnetID: "labnet", LocalNodeID: "primary", InstanceID: "main", Channel: protocol.TransportModeSchemeATailnetHTTP}
	cfg := server.PrivateConfig{Namespace: ns, AgentID: "main", ReaderNodeID: "reader", AgentDigest: sha256.Sum256([]byte(rand.Text())), ReaderDigest: sha256.Sum256([]byte(rand.Text())), WhoIs: receiver.identify(t, phone)}
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "metrics.sqlite"))
	if err != nil {
		t.Fatal("open test store")
	}
	t.Cleanup(func() {
		if db.Close() != nil {
			t.Error("close test store")
		}
	})
	access, err := storage.OpenCollectorAccess(ctx, filepath.Join(t.TempDir(), "grants.sqlite"), server.WebScope(cfg))
	if err != nil {
		t.Fatal("open test grants")
	}
	t.Cleanup(func() {
		if access.Close() != nil {
			t.Error("close test grants")
		}
	})
	cfg.Collectors = access
	issue, role := ingest.IssueInvitation, "bootstrap-token"
	if direct {
		issue, role = ingest.IssueEmbedded, "token"
	}
	token, ticket, err := issue(ns, receiver.ip.String(), phone)
	if err != nil {
		t.Fatal("issue synthetic credential")
	}
	defer token.Clear()
	defer ticket.Bearer.Clear()
	digest := sha256.Sum256([]byte(ticket.Bearer.Value()))
	ref := "-"
	if direct {
		state, err := access.RequestMode(ctx, ns, phone, digest, time.Now(), protocol.AgentModeEmbedded)
		if err != nil || state != "pending" || !ingest.EmbeddedCollector(ticket.Agent) {
			t.Fatal("issue pending direct grant")
		}
		rows, err := access.List(ctx, time.Now(), true)
		if err != nil || len(rows) != 1 || rows[0].State != "pending" || rows[0].AgentID != ticket.Agent ||
			rows[0].NodeID != phone || rows[0].InstanceID != ticket.Namespace.InstanceID ||
			access.Decide(ctx, ticket.Agent, "approve", time.Now()) != nil {
			t.Fatal("direct grant binding or approval")
		}
	} else {
		ref, err = access.InviteEmbedded(ctx, ns, phone, digest, time.Now())
		if err != nil {
			t.Fatal("prepare test invitation")
		}
	}
	h, err := server.NewPrivateHandler(db, cfg)
	if err != nil {
		t.Fatal("private receiver")
	}
	lab := &deliveryLab{t: t, access: access, handler: h, phone: phone, direct: direct, proof: sha256.Sum256([]byte("Bearer " + ticket.Bearer.Value()))}
	lab.start(t, ctx, receiver)
	if send(role, token.Value(), ref) != nil {
		t.Fatal("fixture handoff")
	}
	return deliveryTarget{ns: ns, db: db, lab: lab}
}

func runDelivery(t *testing.T, device deviceCommand, direct bool) {
	for _, name := range []string{"TS_AUTHKEY", "TS_AUTH_KEY", "TS_CONTROL_URL", "TS_CLIENT_ID", "TS_CLIENT_SECRET", "TS_ID_TOKEN", "TS_AUDIENCE"} {
		t.Setenv(name, "")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 240*time.Second)
	defer cancel()
	// Two USB bridges, both loopback only. AllOnline is the synthetic
	// control map input for a focus probe. Its RTT must come from Disco.
	relay := derpserver.New(key.NewNode(), logger.Discard)
	t.Cleanup(func() {
		if relay.Close() != nil {
			t.Error("close relay")
		}
	})
	derp := httptest.NewUnstartedServer(derpserver.Handler(relay))
	derp.Config.ErrorLog = logger.StdLogger(logger.Discard)
	derp.StartTLS()
	t.Cleanup(derp.Close)
	relayPort := loopbackPort(t, derp)
	pin := sha256.Sum256(derp.Certificate().Raw)
	dm := &tailcfg.DERPMap{Regions: map[tailcfg.DERPRegionID]*tailcfg.DERPRegion{1: {RegionID: 1, RegionCode: "lab", Nodes: []*tailcfg.DERPNode{{
		Name: "lab1", RegionID: 1, HostName: "127.0.0.1", IPv4: "127.0.0.1", IPv6: "none", STUNPort: -1, DERPPort: relayPort, CertName: fmt.Sprintf("sha256-raw:%x", pin),
	}}}}}
	controller := &testcontrol.Server{DERPMap: dm, Logf: logger.Discard, CollectServices: "false", AllOnline: true}
	ctl := httptest.NewUnstartedServer(controller)
	ctl.Config.ErrorLog = logger.StdLogger(logger.Discard)
	controller.HTTPTestServer = ctl
	ctl.Start()
	t.Cleanup(ctl.Close)
	controlPort := loopbackPort(t, ctl)
	receiver := startLabPeer(t, ctx, ctl.URL, "delivery-receiver")
	focus := startLabPeer(t, ctx, ctl.URL, "delivery-focus")
	if receiver.id == focus.id || receiver.ip == focus.ip || len(controller.AllNodes()) != 2 {
		t.Fatal("distinct local peers")
	}

	var cmd *exec.Cmd
	if device == nil {
		path, _ := pinnedMobileCore(t, "mobile-core-3b.test.exe")
		cmd = exec.CommandContext(ctx, path, "-test.run=^TestObserverLabDelivery$", "-test.timeout=195s")
	} else {
		cmd = device(ctx, [4]int{controlPort, relayPort})
	}
	cmd.Dir = t.TempDir()
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal("staged input")
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		if input.Close() != nil {
			t.Error("close input")
		}
		t.Fatal("staged output")
	}
	if cmd.Start() != nil {
		if errors.Join(input.Close(), output.Close()) != nil {
			t.Error("close pipes")
		}
		t.Fatal("staged launch")
	}
	// Never forward process output, command arguments, or invitation data.
	marks := make(chan string, 10)
	exited := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(output)
		var receiptErr error
		for sc.Scan() {
			stage, ok := strings.CutPrefix(sc.Text(), "LAB_DELIVERY ")
			if !ok {
				continue
			}
			switch stage {
			case "joined", "verified", "replayed", "resumed", "isolated", "drained", "revoked",
				"alternate-queued", "alternate-drained", "alternate-revoked":
				select {
				case marks <- stage:
				default:
					receiptErr = errors.New("extra receipt")
				}
			default:
				receiptErr = errors.New("invalid receipt")
			}
		}
		close(marks)
		exited <- errors.Join(sc.Err(), receiptErr, cmd.Wait())
	}()
	finish := func() {
		if input.Close() != nil {
			t.Error("close staged input")
		}
		select {
		case err := <-exited:
			if err != nil || len(marks) != 0 {
				t.Error("staged core exit or extra receipts")
			}
		case <-time.After(20 * time.Second):
			cancel()
			<-exited
			t.Error("staged shutdown timeout")
		}
	}
	defer finish()
	expect := func(stage string) {
		t.Helper()
		select {
		case v := <-marks:
			if v != stage {
				t.Fatalf("missing receipt %s", stage)
			}
		case <-ctx.Done():
			t.Fatalf("timeout waiting for %s", stage)
		}
		fmt.Println("DELIVERY stage=" + stage)
	}
	if _, err := fmt.Fprintln(input, controlPort); err != nil {
		t.Fatal("control handoff")
	}
	expect("joined")
	phoneID := func() string {
		t.Helper()
		nodes := controller.AllNodes()
		if len(nodes) != 3 {
			t.Fatal("test network membership")
		}
		for _, node := range nodes {
			if node.Hostinfo.Valid() && node.Hostinfo.Hostname() == "delivery-phone" &&
				node.StableID != "" && string(node.StableID) != receiver.id && string(node.StableID) != focus.id {
				return string(node.StableID)
			}
		}
		t.Fatal("missing test node")
		return ""
	}
	phone := phoneID()
	checkEcho := startFocusEcho(t, ctx, focus, phone)
	primary := startDeliveryTarget(t, ctx, receiver, phone, direct, func(role, value, ref string) error {
		_, err := fmt.Fprintln(input, receiver.id, receiver.ip.String(), focus.id, focus.ip.String(), role, value, ref)
		return err
	})
	ns, db, lab := primary.ns, primary.db, primary.lab
	expect("verified")
	expect("replayed")
	expect("resumed")
	checkEcho()
	if phoneID() != phone {
		t.Fatal("test identity changed")
	}
	grant := lab.check(ctx, "resumed")
	ns.LocalNodeID, ns.InstanceID = phone, grant.InstanceID
	checkHistory := func(samples, breaks int) (uint64, uint64) {
		t.Helper()
		nodes, err := db.Nodes(ctx, ns.TailnetID)
		if err != nil || len(nodes) != 1 || nodes[0].NodeID != phone || nodes[0].AgentID != grant.AgentID || nodes[0].Snapshot == nil || nodes[0].Snapshot.AgentMode != protocol.AgentModeEmbedded {
			t.Fatal("missing Embedded snapshot")
		}
		latest, received := nodes[0].Snapshot.LatestDiagnostic, nodes[0].ReceivedAt
		if latest == nil || received == nil || latest.CapturedAt.IsZero() || latest.CapturedAt.Sub(*received) > history.MaxLead {
			t.Fatal("missing timestamp or clock lead outside history policy")
		}
		readHistory := func() history.Report {
			t.Helper()
			report, err := db.LinkHistory(ctx, ns, grant.AgentID, focus.id, time.Now())
			if err != nil || report.Traffic == nil || report.Limited || report.ProbesLimited || report.Excluded != 0 {
				t.Fatal("incomplete or excluded link history")
			}
			return report
		}
		report := readHistory()
		fmt.Printf("DELIVERY immediate_samples=%d intervals=%d breaks=%d probes=%d capture_minus_receive_ms=%d capture_minus_window_ms=%d\n", report.Samples, report.Traffic.Intervals, report.Traffic.Breaks, len(report.Probes), latest.CapturedAt.Sub(*received).Milliseconds(), latest.CapturedAt.Sub(report.End).Milliseconds())
		// HistoryRange retains the UTC bounds and excludes future captures.
		// Allow until the next millisecond for scheduling precision, only if
		// the stored capture is ahead. Don't advance either clock or retry
		// based on the number of samples we would like to see.
		if latest.CapturedAt.After(report.End) {
			waitForDeliveryCapture(t, ctx, latest.CapturedAt)
			report = readHistory()
			if latest.CapturedAt.After(report.End) {
				t.Fatal("latest capture still outside actual window")
			}
		}
		var tx, rx uint64
		for _, row := range report.Traffic.Paths {
			tx += row.TxBytes
			rx += row.RxBytes
		}
		fmt.Printf("DELIVERY samples=%d intervals=%d breaks=%d probes=%d tx=%d rx=%d\n", report.Samples, report.Traffic.Intervals, report.Traffic.Breaks, len(report.Probes), tx, rx)
		if report.Samples != samples || report.Traffic.Intervals != 2 || report.Traffic.Breaks != breaks || report.Traffic.Resets != 0 || tx < 4096 || rx < 4096 || len(report.Probes) != 1 {
			t.Fatal("incorrect history, traffic or probe count")
		}
		p := report.Probes[0]
		if p.Outcome != ingest.ProbeReceived || p.Trigger != ingest.ProbeReasonFocus || p.Method != "disco" || p.RTTMs == nil || *p.RTTMs <= 0 || p.Attempt != 1 || p.HourlySession != 1 {
			t.Fatal("focus probe missing or unsuccessful")
		}
		return tx, rx
	}
	tx, rx := checkHistory(4, 1)
	if _, err := fmt.Fprintln(input, "interrupt"); err != nil {
		t.Fatal("pending interruption handoff")
	}
	expect("isolated")
	if lab.check(ctx, "isolated").AgentID != grant.AgentID {
		t.Fatal("grant changed during interruption")
	}
	uncommitted, err := db.LinkHistory(ctx, ns, grant.AgentID, focus.id, time.Now())
	if err != nil || uncommitted.Limited || uncommitted.Samples != 4 {
		t.Fatal("pending snapshot unexpectedly stored")
	}
	var alternate deliveryTarget
	var other storage.CollectorGrant
	if direct {
		// Give the focus peer a separate receiving role. No requests may
		// reach the inactive site, even an anonymous identity challenge.
		lab.pause(true)
		alternate = startDeliveryTarget(t, ctx, focus, phone, true, func(role, value, ref string) error {
			if role != "token" || ref != "-" {
				return errors.New("unexpected alternate credential role")
			}
			_, err := fmt.Fprintln(input, "alternate", value)
			return err
		})
		expect("alternate-queued")
		alternate.lab.pause(true)
		other = alternate.lab.check(ctx, "alternate-queued")
		if other.AgentID == grant.AgentID || other.InstanceID == grant.InstanceID || lab.proof == alternate.lab.proof || !separatePending(lab, alternate.lab) || phoneID() != phone {
			t.Fatal("secondary identity or pending snapshot not isolated")
		}
		alternate.checkSecondary(t, ctx, other, receiver.id, false)
		if lab.check(ctx, "isolated").AgentID != grant.AgentID {
			t.Fatal("inactive grant changed")
		}
		lab.pause(false)
	}
	if _, err := fmt.Fprintln(input, "drain"); err != nil {
		t.Fatal("pending recovery handoff")
	}
	expect("drained")
	if lab.check(ctx, "drained").AgentID != grant.AgentID || phoneID() != phone {
		t.Fatal("identity changed after draining pending snapshots")
	}
	if afterTx, afterRx := checkHistory(6, 3); afterTx != tx || afterRx != rx {
		t.Fatal("traffic attributed across writer restarts")
	}
	if direct {
		lab.pause(true)
		alternate.lab.pause(false)
		if _, err := fmt.Fprintln(input, "drain-alternate"); err != nil {
			t.Fatal("alternate resume handoff")
		}
		expect("alternate-drained")
		if alternate.lab.check(ctx, "alternate-drained").AgentID != other.AgentID || phoneID() != phone {
			t.Fatal("alternate grant or phone changed")
		}
		alternate.checkSecondary(t, ctx, other, receiver.id, true)
		if alternate.lab.access.Decide(ctx, other.AgentID, "revoke", time.Now()) != nil {
			t.Fatal("alternate revocation")
		}
		if _, err := fmt.Fprintln(input, "revoke-alternate"); err != nil {
			t.Fatal("alternate revocation handoff")
		}
		expect("alternate-revoked")
		alternate.lab.pause(true)
		if alternate.lab.check(ctx, "alternate-revoked").AgentID != other.AgentID || lab.check(ctx, "drained").AgentID != grant.AgentID {
			t.Fatal("grant changed after alternate revocation")
		}
		alternate.checkSecondary(t, ctx, other, receiver.id, true)
		lab.pause(false)
	}
	if lab.access.Decide(ctx, grant.AgentID, "revoke", time.Now()) != nil {
		t.Fatal("revoke test grant")
	}
	if _, err := fmt.Fprintln(input, "revoked"); err != nil {
		t.Fatal("revocation handoff")
	}
	expect("revoked")
	if lab.check(ctx, "revoked").AgentID != grant.AgentID {
		t.Fatal("grant changed")
	}
	if direct {
		if phoneID() != phone || alternate.lab.check(ctx, "alternate-revoked").AgentID != other.AgentID {
			t.Fatal("identity or inactive receiver changed")
		}
		fmt.Println("DELIVERY rotation=A-B-A-B isolated_queues=2 cross_tokens_blocked=2 inactive_requests=0 secondary_attempts=4 secondary_stored=2 secondary_401=1 quiet_s=34")
		fmt.Println("DELIVERY claims=0 checks=0 precommit_503=2 postcommit_503=1 replayed=3 acknowledged=6 isolated=4 focus=1 revoked=1 status=401 quiet_s=34")
	} else {
		fmt.Println("DELIVERY claims=1 precommit_503=2 postcommit_503=1 replayed=3 acknowledged=6 isolated=4 focus=1 revoked=1")
	}
}

func waitForDeliveryCapture(t *testing.T, ctx context.Context, captured time.Time) {
	t.Helper()
	wait := time.Until(captured.Truncate(time.Millisecond).Add(time.Millisecond))
	if wait > history.MaxLead+time.Millisecond {
		t.Fatal("capture beyond the history wait bound")
	}
	if wait > 0 {
		select {
		case <-ctx.Done():
			t.Fatal("clock wait canceled")
		case <-time.After(wait):
		}
	}
}

// One pending sample and a fresh writer produce two sessions. Do not
// attribute any traffic or active probe across that boundary.
func (d deliveryTarget) checkSecondary(t *testing.T, ctx context.Context, grant storage.CollectorGrant, peer string, committed bool) {
	t.Helper()
	ns := d.ns
	ns.LocalNodeID, ns.InstanceID = grant.NodeID, grant.InstanceID
	nodes, err := d.db.Nodes(ctx, ns.TailnetID)
	if err != nil || len(nodes) != 1 || nodes[0].AgentID != grant.AgentID ||
		nodes[0].NodeID != grant.NodeID || nodes[0].InstanceID != grant.InstanceID {
		t.Fatal("unexpected secondary registration")
	}
	node := nodes[0]
	if !committed {
		// Registration alone cannot establish a visible link. An empty
		// successful query would incorrectly suggest the peer was observed.
		rep, err := d.db.LinkHistory(ctx, ns, grant.AgentID, peer, time.Now())
		if node.Snapshot != nil || node.ReceivedAt != nil || node.SessionID != "" ||
			err != storage.ErrLinkUnavailable || rep.Samples != 0 || rep.Traffic != nil || len(rep.Probes) != 0 {
			t.Fatal("pending alternate batch unexpectedly visible")
		}
		return
	}
	if node.Snapshot == nil || node.Snapshot.LatestDiagnostic == nil || node.ReceivedAt == nil ||
		node.SessionID == "" || node.Snapshot.ProbeMode != protocol.ProbeModePassive {
		t.Fatal("missing secondary snapshot")
	}
	captured := node.Snapshot.LatestDiagnostic.CapturedAt
	if captured.IsZero() || captured.Sub(*node.ReceivedAt) > history.MaxLead {
		t.Fatal("unexpected alternate capture clock")
	}
	waitForDeliveryCapture(t, ctx, captured)
	rep, err := d.db.LinkHistory(ctx, ns, grant.AgentID, peer, time.Now())
	if err != nil || rep.Limited || rep.ProbesLimited || rep.Excluded != 0 || len(rep.Probes) != 0 {
		t.Fatal("unexpected alternate history")
	}
	if rep.Samples != 2 || rep.Traffic == nil || rep.Traffic.Intervals != 0 || rep.Traffic.Breaks != 1 || rep.Traffic.Resets != 0 || len(rep.Traffic.Paths) != 0 {
		t.Fatal("unexpected alternate delivery counts")
	}
}

func startFocusEcho(t *testing.T, ctx context.Context, p labPeer, phone string) func() {
	t.Helper()
	who := p.identify(t, phone)
	l, err := p.server.Listen("tcp", ":23417")
	if err != nil {
		t.Fatal("focus listener")
	}
	var count atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			buf := make([]byte, 4096)
			err = c.SetDeadline(time.Now().Add(12 * time.Second))
			if err == nil {
				_, err = who(ctx, c.RemoteAddr().String())
			}
			if err == nil {
				_, err = io.ReadFull(c, buf)
			}
			if err == nil {
				_, err = io.Copy(c, bytes.NewReader(buf))
			}
			if errors.Join(err, c.Close()) != nil || count.Add(1) > 2 {
				t.Error("invalid focus exchange")
				return
			}
		}
	}()
	t.Cleanup(func() {
		if l.Close() != nil {
			t.Error("close echo")
		}
		<-done
	})
	return func() {
		if count.Load() != 2 {
			t.Fatal("focus echo count")
		}
	}
}

// The outer layer sees the two roles, never the raw subscription token.
// The protocol's content digest excludes per-attempt transport fields.
type deliveryLab struct {
	t                                                    *testing.T
	access                                               *storage.CollectorAccess
	handler                                              http.Handler
	phone                                                string
	direct                                               bool
	proof                                                [32]byte
	mu                                                   sync.Mutex
	claims, checks, rejected, registered, attempts, acks int
	retry                                                string
	committed                                            protocol.BatchAck
	replayChecked, paused                                bool
}

func (l *deliveryLab) pause(paused bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.paused == paused {
		l.t.Fatal("invalid target transition")
	}
	l.paused = paused
}

func (l *deliveryLab) pendingDigest() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.paused {
		return ""
	}
	return l.retry
}

func separatePending(a, b *deliveryLab) bool {
	first, second := a.pendingDigest(), b.pendingDigest()
	return first != "" && second != "" && first != second
}

func (l *deliveryLab) start(t *testing.T, ctx context.Context, p labPeer) {
	listener, err := p.server.Listen("tcp", ":8080")
	if err != nil {
		t.Fatal("receiver listener")
	}
	srv := &http.Server{Handler: l, ErrorLog: logger.StdLogger(logger.Discard), ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 12 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(listener) }()
	t.Cleanup(func() {
		grace, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		if srv.Shutdown(grace) != nil || !errors.Is(<-done, http.ErrServerClosed) {
			t.Error("close receiver")
		}
	})
}

func (l *deliveryLab) check(ctx context.Context, stage string) storage.CollectorGrant {
	l.t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	state, denied := "active", 0
	var queries, uploads, acks int
	wantReplay := true
	switch stage {
	case "alternate-queued":
		uploads, acks, wantReplay = 1, 0, false
	case "alternate-revoked":
		state, denied = "revoked", 1
		fallthrough
	case "alternate-drained":
		uploads, acks = 4, 2
	case "resumed":
		queries, uploads, acks = 3, 6, 4
	case "isolated":
		queries, uploads, acks = 4, 7, 4
	case "revoked":
		state, denied = "revoked", 1
		fallthrough
	case "drained":
		queries, uploads, acks = 5, 9, 6
	default:
		l.t.Fatal("unknown receiver checkpoint")
	}
	claims := 1
	if l.direct {
		claims, queries = 0, 0
	}
	if l.claims != claims || l.checks != queries || l.rejected != denied || l.registered != uploads || l.attempts != uploads || l.acks != acks || l.replayChecked != wantReplay {
		l.t.Fatalf("claims=%d checks=%d denied=%d registrations=%d attempts=%d accepted=%d", l.claims, l.checks, l.rejected, l.registered, l.attempts, l.acks)
	}
	grants, err := l.access.List(ctx, time.Now(), true)
	if err != nil || len(grants) != 1 || grants[0].State != state || grants[0].NodeID != l.phone || !ingest.EmbeddedCollector(grants[0].AgentID) {
		l.t.Fatal("unexpected collector")
	}
	return grants[0]
}

const (
	deliveryClaim    = "/api/v1/collectors/embedded/bootstrap"
	deliveryQuery    = "/api/v1/collectors/embedded/bootstrap-state"
	deliveryVerify   = "/api/v1/collectors/embedded/verify"
	deliveryRegister = "/api/v1/agents/register"
	deliveryBatch    = "/api/v1/telemetry/batch"
)

// Called with mu held. A direct grant can never be used to enroll or poll.
// After a direct rejection even another anonymous challenge fails the test.
func (l *deliveryLab) permits(path, auth string) bool {
	if l.paused || (l.direct && l.rejected != 0) {
		return false
	}
	if path == deliveryVerify {
		return auth == ""
	}
	if auth == "" {
		return false
	}
	matched := sha256.Sum256([]byte(auth)) == l.proof
	switch path {
	case deliveryClaim:
		return !l.direct && matched
	case deliveryQuery:
		return !l.direct && !matched
	case deliveryRegister, deliveryBatch:
		return matched == l.direct
	default:
		return false
	}
}

func (l *deliveryLab) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	claim, query, verify := r.URL.Path == deliveryClaim, r.URL.Path == deliveryQuery, r.URL.Path == deliveryVerify
	batch, register := r.URL.Path == deliveryBatch, r.URL.Path == deliveryRegister
	if !l.permits(r.URL.Path, r.Header.Get("Authorization")) {
		l.t.Error("unexpected route or credential role")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if batch {
		sum, err := snapshotDigest(r)
		if err != nil {
			l.t.Error("bad batch")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		l.attempts++
		replay := l.attempts == 2 || l.attempts == 4 || l.attempts == 8
		if replay != (sum == l.retry) {
			l.t.Error("unexpected pending snapshot or replay order")
			w.WriteHeader(http.StatusConflict)
			return
		}
		l.retry = sum
		if l.attempts == 1 || l.attempts == 7 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
	}
	rec := httptest.NewRecorder()
	l.handler.ServeHTTP(rec, r)
	if register && rec.Code == http.StatusNoContent {
		l.registered++
	} else if l.direct && register && rec.Code == http.StatusUnauthorized {
		l.rejected++
	} else if !l.direct && query && (rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden) {
		l.rejected++
	} else if rec.Code != http.StatusOK {
		l.t.Errorf("receiver returned %d (challenge=%t claim=%t state=%t upload=%t)", rec.Code, verify, claim, query, batch)
	} else {
		switch {
		case claim:
			l.claims++
			gs, err := l.access.List(r.Context(), time.Now(), true)
			if l.claims != 1 || err != nil || len(gs) != 1 || gs[0].State != "pending" || gs[0].NodeID != l.phone || !ingest.EmbeddedCollector(gs[0].AgentID) || l.access.Decide(r.Context(), gs[0].AgentID, "approve", time.Now()) != nil {
				l.t.Error("unexpected claim or synthetic approval")
				w.WriteHeader(http.StatusForbidden)
				return
			}
		case query:
			l.checks++
		case batch:
			if l.attempts == 3 || l.attempts == 4 {
				// The production receiver has already returned success. Withhold
				// that receipt once and pass the retry to the same handler.
				var ack protocol.BatchAck
				if err := json.Unmarshal(rec.Body.Bytes(), &ack); err != nil || ack.SchemaVersion != protocol.CurrentSchemaVersion || ack.BatchID == "" ||
					ack.IdempotencyKey.Validate() != nil || ack.ConflictCount != 0 || ack.QuarantinedCount != 0 ||
					ack.AckedThroughSeq != ack.IdempotencyKey.Sequence {
					l.t.Error("invalid committed receipt")
					w.WriteHeader(http.StatusConflict)
					return
				}
				if l.attempts == 3 {
					if ack.AcceptedCount < 0 || ack.DuplicateCount != 0 {
						l.t.Error("first commit was not new")
						w.WriteHeader(http.StatusConflict)
						return
					}
					l.committed = ack
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				if !matchesReplay(l.committed, ack) {
					l.t.Error("replay stored new data or acknowledged a different batch")
					w.WriteHeader(http.StatusConflict)
					return
				}
				l.replayChecked = true
			}
			l.acks++
		}
	}
	for key, values := range rec.Header() {
		for _, v := range values {
			w.Header().Add(key, v)
		}
	}
	w.WriteHeader(rec.Code)
	if _, err := io.Copy(w, rec.Body); err != nil {
		l.t.Error("receiver write")
	}
}

func matchesReplay(first, retry protocol.BatchAck) bool {
	// Heartbeats may have no events. The history query independently
	// checks the number of persisted samples.
	return first.BatchID == retry.BatchID && first.IdempotencyKey == retry.IdempotencyKey &&
		first.AckedThroughSeq == retry.AckedThroughSeq && retry.AcceptedCount == 0 &&
		retry.DuplicateCount == first.AcceptedCount
}

func snapshotDigest(r *http.Request) (string, error) {
	const zero = ""
	raw, err := io.ReadAll(io.LimitReader(r.Body, protocol.MaxCompressedBatchBytes+1))
	if errors.Join(err, r.Body.Close()) != nil || len(raw) > protocol.MaxCompressedBatchBytes {
		return zero, errors.New("read batch")
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	var rd io.Reader = bytes.NewReader(raw)
	var z *gzip.Reader
	switch r.Header.Get("Content-Encoding") {
	case "gzip":
		z, err = gzip.NewReader(rd)
		if err != nil {
			return zero, errors.New("gzip")
		}
		rd = z
	case "":
	default:
		return zero, errors.New("content encoding")
	}
	b, err := protocol.DecodeBatchJSON(rd)
	if z != nil {
		err = errors.Join(err, z.Close())
	}
	if err != nil || b == nil || b.Node.AgentMode != protocol.AgentModeEmbedded {
		return zero, errors.New("invalid snapshot")
	}
	digest, err := b.ComputeContentDigest()
	if err != nil || digest != b.PayloadSHA256 {
		return zero, errors.New("snapshot digest mismatch")
	}
	return digest, nil
}

func TestMobileDeliveryGuards(t *testing.T) {
	t.Run("pending-visibility", func(t *testing.T) {
		ctx := t.Context()
		db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "pending.sqlite"))
		if err != nil {
			t.Fatal("open isolated pending store")
		}
		defer func() {
			if db.Close() != nil {
				t.Error("close pending store")
			}
		}()
		b := protocol.TailnetBinding{ControlURL: "https://control.example.invalid", TailnetID: "labnet", NodeID: "phone"}
		g := storage.CollectorGrant{AgentID: "ec-" + strings.Repeat("b", 32), InstanceID: "instance", NodeID: b.NodeID}
		if err := db.Register(ctx, g.AgentID, g.InstanceID, b); err != nil {
			t.Fatal("pending registration failed")
		}
		d := deliveryTarget{db: db, ns: protocol.NamespaceBinding{ServerURL: "http://100.64.0.2:8080",
			ServerNodeID: "alternate", TailnetID: b.TailnetID, Channel: protocol.TransportModeSchemeATailnetHTTP}}
		d.checkSecondary(t, ctx, g, "primary", false)
	})
	t.Run("inactive-target", func(t *testing.T) {
		a := &deliveryLab{t: t, retry: "first", direct: true, proof: sha256.Sum256([]byte("first-proof"))}
		b := &deliveryLab{t: t, retry: "second", direct: true, proof: sha256.Sum256([]byte("second-proof"))}
		if separatePending(a, b) {
			t.Fatal("active targets accepted")
		}
		a.pause(true)
		b.pause(true)
		if !separatePending(a, b) || a.permits(deliveryVerify, "") || a.permits(deliveryBatch, "first-proof") {
			t.Fatal("inactive target accepted request or lost pending batch")
		}
		b.retry = a.retry
		if separatePending(a, b) {
			t.Fatal("shared pending batch")
		}
		b.retry = ""
		if separatePending(a, b) {
			t.Fatal("empty pending batch")
		}
		b.pause(false)
		if !b.permits(deliveryBatch, "second-proof") || b.permits(deliveryBatch, "first-proof") {
			t.Fatal("alternate grant binding")
		}
	})
	t.Run("credential-roles", func(t *testing.T) {
		const primary, secondary = "synthetic-primary", "synthetic-secondary"
		for _, direct := range []bool{false, true} {
			lab := &deliveryLab{direct: direct, proof: sha256.Sum256([]byte(primary))}
			writer := secondary
			if direct {
				writer = primary
			}
			for _, route := range []string{deliveryClaim, deliveryQuery, deliveryVerify, deliveryRegister, deliveryBatch, "/unrelated"} {
				for _, auth := range []string{"", primary, secondary} {
					want := route == deliveryVerify && auth == "" ||
						!direct && route == deliveryClaim && auth == primary ||
						!direct && route == deliveryQuery && auth == secondary ||
						(route == deliveryRegister || route == deliveryBatch) && auth == writer
					if lab.permits(route, auth) != want {
						t.Fatal("credential role mismatch")
					}
					if direct {
						lab.rejected = 1
						if lab.permits(route, auth) {
							t.Fatal("request allowed after rejection")
						}
						lab.rejected = 0
					}
				}
			}
		}
	})
	b := protocol.TelemetryBatch{
		SchemaVersion: protocol.CurrentSchemaVersion, BatchID: "batch", BootID: "boot",
		IdempotencyKey: protocol.IdempotencyKey{AgentID: "agent", InstanceID: "instance", SessionID: "session", Sequence: 1},
		Node:           protocol.NodeSnapshot{Binding: protocol.TailnetBinding{ControlURL: "https://controlplane.tailscale.com", TailnetID: "labnet", NodeID: "test", TailnetIPv4: "100.64.0.10"}, AgentMode: protocol.AgentModeEmbedded},
	}
	request := func(b protocol.TelemetryBatch, encoding string) *http.Request {
		t.Helper()
		raw, err := protocol.EncodeBatchJSON(&b)
		if err != nil {
			t.Fatal("fixture encode")
		}
		if encoding == "gzip" {
			var buf bytes.Buffer
			z := gzip.NewWriter(&buf)
			if _, err := z.Write(raw); errors.Join(err, z.Close()) != nil {
				t.Fatal("fixture compression")
			}
			raw = buf.Bytes()
		}
		r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw))
		r.Header.Set("Content-Encoding", encoding)
		return r
	}
	committed := protocol.BatchAck{BatchID: b.BatchID, IdempotencyKey: b.IdempotencyKey, AckedThroughSeq: 1, AcceptedCount: 2}
	retry := committed
	retry.AcceptedCount, retry.DuplicateCount = 0, 2
	if !matchesReplay(committed, retry) {
		t.Fatal("valid replay rejected")
	}
	for _, change := range []func(*protocol.BatchAck){
		func(a *protocol.BatchAck) { a.BatchID = "new" },
		func(a *protocol.BatchAck) { a.IdempotencyKey.SessionID = "new" },
		func(a *protocol.BatchAck) { a.AckedThroughSeq++ },
		func(a *protocol.BatchAck) { a.AcceptedCount++ },
		func(a *protocol.BatchAck) { a.DuplicateCount-- },
	} {
		bad := retry
		change(&bad)
		if matchesReplay(committed, bad) {
			t.Fatal("invalid repeated receipt accepted")
		}
	}
	first, err := snapshotDigest(request(b, ""))
	if err != nil || len(first) != 64 {
		t.Fatal("initial digest")
	}
	b.SentAt = time.Now()
	b.ClockExchange = &protocol.ClockExchangeWire{T1: b.SentAt}
	if retry, err := snapshotDigest(request(b, "gzip")); err != nil || retry != first {
		t.Fatal("transport metadata changed retry digest")
	}
	b.BatchID = "different"
	if changed, err := snapshotDigest(request(b, "")); err != nil || changed == first {
		t.Fatal("changed upload accepted as retry")
	}
	b.PayloadSHA256 = first
	if _, err := snapshotDigest(request(b, "gzip")); err == nil {
		t.Fatal("stale digest")
	}
	b.PayloadSHA256 = ""
	for _, encoding := range []string{"br", "truncated", "oversized"} {
		r := request(b, encoding)
		switch encoding {
		case "truncated":
			r.Header.Set("Content-Encoding", "gzip")
		case "oversized":
			r.Header.Del("Content-Encoding")
			r.Body = io.NopCloser(bytes.NewReader(make([]byte, protocol.MaxCompressedBatchBytes+1)))
		}
		if _, err := snapshotDigest(r); err == nil {
			t.Fatal("malformed payload")
		}
	}
	b.Node.AgentMode = protocol.AgentModeLite
	if _, err := snapshotDigest(request(b, "")); err == nil {
		t.Fatal("non-embedded payload")
	}
}
