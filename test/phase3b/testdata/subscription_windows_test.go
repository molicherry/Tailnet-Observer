//go:build windows && integration && androidapp && ts_omit_logtail && observer_delivery && observer_subscription

// D07, T33, T73, T81, AT09, AT35. A production outbound must refuse to
// report under testcontrol, even with a valid, approved synthetic token.
// The Android variant uses the original profile screen. The per-run URL
// must never be supplied on a command line or written to a test log.
package mobileapp_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/derp/derpserver"
	"tailscale.com/tailcfg"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/key"
	"tailscale.com/types/logger"
)

// Each staged update may be fetched once. Neither a probe of the publicly
// guessable path nor an automatic second fetch can reveal the configuration.
type subSource struct {
	mu         sync.Mutex
	path, host string
	payload    []byte
	reads      int
}

func (s *subSource) offer(t *testing.T, index int, text string) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.payload) != 0 || s.reads != index || len(text) == 0 || len(text) > 4096 {
		t.Fatal("unexpected profile stage")
	}
	s.payload = []byte(text)
}

func (s *subSource) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.payload)
	s.payload = nil
}

func (s *subSource) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || peer.Addr() != netip.MustParseAddr("127.0.0.1") || r.Header.Get("Authorization") != "" ||
		len(s.payload) == 0 || r.Method != "GET" || r.Host != s.host || r.RequestURI != s.path || r.URL.Path != s.path || r.URL.RawQuery != "" || r.URL.IsAbs() || r.ContentLength != 0 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	defer func() { clear(s.payload); s.payload = nil }()
	w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=observer.yaml")
	if n, err := w.Write(s.payload); err == nil && n == len(s.payload) {
		s.reads++
	}
}

func (s *subSource) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

func TestSubscriptionGuard(t *testing.T) {
	p := &subSource{host: "127.0.0.1:45678", path: "/" + rand.Text() + "/observer.yaml"}
	p.offer(t, 0, "marker")
	const client = "127.0.0.1:43210"
	request := func(method, host, uri, remote, auth string) int {
		r := httptest.NewRequest(method, uri, nil)
		r.Host, r.RemoteAddr = host, remote
		if auth != "" {
			r.Header.Set("Authorization", auth)
		}
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		if w.Header().Get("Cache-Control") != "no-store" || (w.Body.String() == "marker") != (w.Code == http.StatusOK) {
			t.Error("unexpected response or cache policy")
		}
		return w.Code
	}
	for i, tc := range []struct{ method, host, uri, remote, auth string }{
		{"GET", p.host, "/observer.yaml", client, ""},
		{"POST", p.host, p.path, client, ""},
		{"GET", "other.invalid", p.path, client, ""},
		{"GET", p.host, p.path + "?r=0", client, ""},
		{"GET", p.host, p.path, "192.0.2.1:4477", ""},
		{"GET", p.host, p.path, client, "unexpected"},
	} {
		if request(tc.method, tc.host, tc.uri, tc.remote, tc.auth) != http.StatusNotFound {
			t.Fatalf("unexpected delivery at step %d", i)
		}
	}
	const clients = 16
	responses := make(chan int, clients)
	start := make(chan struct{})
	for range clients {
		go func() {
			<-start
			responses <- request("GET", p.host, p.path, client, "")
		}()
	}
	close(start)
	readers := 0
	for range clients {
		switch <-responses {
		case http.StatusOK:
			readers++
		case http.StatusNotFound:
		default:
			t.Error("unexpected replay response")
		}
	}
	if readers != 1 || p.count() != 1 || len(p.payload) != 0 || request("GET", p.host, p.path, client, "") != http.StatusNotFound {
		t.Fatal("subscription was reusable")
	}
}

func subWait(t *testing.T, ctx context.Context, limit time.Duration, what string, ready func() bool) {
	t.Helper()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for !ready() {
		select {
		case <-ctx.Done():
			t.Fatal("cancelled during " + what)
		case <-timer.C:
			t.Fatal("timeout during " + what)
		case <-tick.C:
		}
	}
}

func runSubscriptionCore(t *testing.T, ctx context.Context, port, control, echo int, capability string) (func(int, string, [32]byte), func()) {
	t.Helper()
	file, _ := pinnedMobileCore(t, "mobile-core-3b.test.exe")
	child, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(child, file, "-test.run=^TestObserverSubscription$", "-test.timeout=230s")
	cmd.Dir = t.TempDir()
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		t.Fatal("private input")
	}
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		cancel()
		if e := in.Close(); e != nil {
			t.Error("input close")
		}
		t.Fatal("core start")
	}
	applied := make(chan int, 4)
	done := make(chan error, 1)
	go func() {
		lines := bufio.NewScanner(out)
		n := 0
		for lines.Scan() {
			// No upstream line or profile is relayed, even on failure.
			if n < cap(applied) && lines.Text() == fmt.Sprint("APPLIED ", n) {
				applied <- n
				n++
			}
		}
		close(applied)
		done <- errors.Join(lines.Err(), cmd.Wait())
	}()
	closeCore := func() {
		defer cancel()
		if err := in.Close(); err != nil {
			t.Error("core pipe close")
		}
		select {
		case err := <-done:
			if err != nil {
				t.Error("core failed")
			}
		case <-time.After(12 * time.Second):
			cancel()
			<-done
			t.Error("core shutdown deadline")
		}
	}
	if _, err := fmt.Fprintln(in, port, control, echo, capability); err != nil {
		closeCore()
		t.Fatal("private core input")
	}
	return func(i int, doc string, binding [32]byte) {
		if _, err := fmt.Fprintf(in, "%d %x %x\n", i, sha256.Sum256([]byte(doc)), binding); err != nil {
			t.Fatal("signal refresh")
		}
		select {
		case n, ok := <-applied:
			if !ok || n != i {
				t.Fatal("core apply confirmation")
			}
		case <-ctx.Done():
			t.Fatal("apply timeout")
		}
	}, closeCore
}

// This negative control never substitutes for delivery on an official Tailnet.
func TestSubscriptionDesktop(t *testing.T) { runSubscription(t, false, false) }
func TestSubscriptionAndroid(t *testing.T) { runSubscription(t, true, false) }

// The opt-in phone launcher checks the package digest, UID, process exit
// and new foreground PID. It sends only fixed receipts via the private pipe.
func TestSubscriptionAndroidRestart(t *testing.T) { runSubscription(t, true, true) }

func runSubscription(t *testing.T, android, restart bool) {
	for _, name := range []string{"TS_AUTHKEY", "TS_AUTH_KEY", "TS_CONTROL_URL", "TS_CLIENT_ID", "TS_CLIENT_SECRET", "TS_ID_TOKEN", "TS_AUDIENCE"} {
		t.Setenv(name, "")
	}
	budget := 240 * time.Second
	stageTime := 20 * time.Second
	if android {
		budget = 18 * time.Minute
		stageTime = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(t.Context(), budget)
	t.Cleanup(cancel)
	var seed [32]byte
	rand.Read(seed[:])
	capability := hex.EncodeToString(seed[:])
	clear(seed[:])
	var handset *bufio.Reader
	if android {
		// The USB launcher supplies a temporary random subpath via a private
		// stdin pipe. It must be passed to the app without using the clipboard.
		input := bufio.NewReaderSize(os.Stdin, 67)
		line, err := input.ReadSlice('\n')
		capability = strings.TrimSpace(string(line))
		clear(line)
		buf, decodeErr := hex.DecodeString(capability)
		if err != nil || decodeErr != nil || len(buf) != 32 || strings.ToLower(capability) != capability || bytes.Equal(buf, make([]byte, 32)) {
			t.Fatal("private launch channel required")
		}
		clear(buf)
		if restart {
			handset = input
		}
	}
	controller, receiver, controlPort, relayPort := startSubscriptionLab(t, ctx)
	runSubscriptionSteps(t, ctx, android, stageTime, capability, controller, receiver, controlPort, relayPort, handset)
}

func startSubscriptionLab(t *testing.T, ctx context.Context) (*testcontrol.Server, labPeer, int, int) {
	t.Helper()
	relay := derpserver.New(key.NewNode(), logger.Discard)
	t.Cleanup(func() {
		if relay.Close() != nil {
			t.Error("relay shutdown")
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
	receiver := startLabPeer(t, ctx, ctl.URL, "subscription-observer")
	if len(controller.AllNodes()) != 1 {
		t.Fatal("unexpected peer at startup")
	}
	return controller, receiver, controlPort, relayPort
}

// The fake control server may keep the old key in the map even after a
// logout. Check both the caller's shutdown trace and the peer's identity.
func TestSubscriptionEphemeral(t *testing.T) {
	for _, k := range []string{"TS_AUTHKEY", "TS_AUTH_KEY", "TS_CONTROL_URL", "TS_CLIENT_ID", "TS_CLIENT_SECRET", "TS_ID_TOKEN", "TS_AUDIENCE"} {
		t.Setenv(k, "")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 105*time.Second)
	t.Cleanup(cancel)
	control, peer, port, _ := startSubscriptionLab(t, ctx)
	lc, err := peer.server.LocalClient()
	if err != nil {
		t.Fatal("receiver identity")
	}
	l, err := peer.server.Listen("tcp", net.JoinHostPort(peer.ip.String(), "8080"))
	if err != nil {
		t.Fatal("fixture listener")
	}
	var mu sync.Mutex
	var key0 key.NodePublic
	var stable tailcfg.StableNodeID
	var requests int
	handle := func(w http.ResponseWriter, r *http.Request) {
		check, stop := context.WithTimeout(r.Context(), 3*time.Second)
		defer stop()
		who, err := lc.WhoIs(check, r.RemoteAddr)
		mu.Lock()
		defer mu.Unlock()
		if err != nil || who == nil || who.Node == nil || who.Node.StableID == "" || who.Node.Key.IsZero() ||
			who.Node.Name != deviceName || r.Method != "GET" || r.RequestURI != fmt.Sprint("/check/", requests) ||
			r.Header.Get("Authorization") != "" || len(control.AllNodes()) != 2 ||
			(requests != 0 && (key0 != who.Node.Key || stable != who.Node.StableID)) {
			t.Error("unexpected caller, key rotation or request")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		stable, key0 = who.Node.StableID, who.Node.Key
		requests++
		w.WriteHeader(http.StatusNoContent)
	}
	srv := &http.Server{Handler: http.HandlerFunc(handle), ReadTimeout: 6 * time.Second, WriteTimeout: 8 * time.Second, ErrorLog: logger.StdLogger(logger.Discard)}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(l) }()
	defer func() {
		if srv.Close() != nil || !errors.Is(<-done, http.ErrServerClosed) {
			t.Error("test receiver shutdown")
		}
	}()
	file, _ := pinnedMobileCore(t, "mobile-core-3b.test.exe")
	cmd := exec.CommandContext(ctx, file, "-test.run=^TestObserverEphemeralRefresh$", "-test.timeout=95s")
	cmd.Dir = t.TempDir()
	cmd.Stdin = strings.NewReader(fmt.Sprintln(port, peer.ip))
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		t.Fatal("ephemeral core start")
	}
	scan := bufio.NewScanner(out)
	result := ""
	for scan.Scan() {
		switch scan.Text() {
		case "EPHEMERAL unexpected_logout=true", "EPHEMERAL early_logout=0 final_logout=1":
			result = scan.Text()
		}
	}
	if scan.Err() != nil {
		cancel()
	}
	err = errors.Join(scan.Err(), cmd.Wait())
	mu.Lock()
	defer mu.Unlock()
	fmt.Printf("EPHEMERAL requests=%d nodes=%d\n", requests, len(control.AllNodes()))
	if result != "" {
		fmt.Println(result)
	}
	if err != nil || requests != 5 || result != "EPHEMERAL early_logout=0 final_logout=1" {
		t.Fatal("ephemeral outbound continuity or retirement")
	}
}

func runSubscriptionSteps(t *testing.T, ctx context.Context, android bool, stageTime time.Duration, capability string, controller *testcontrol.Server, receiver labPeer, controlPort, relayPort int, handset *bufio.Reader) {
	t.Helper()
	data := make([]byte, 4096)
	rand.Read(data)
	var echoes atomic.Int32
	echo := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.RequestURI != "/echo" || r.ContentLength != int64(len(data)) {
			w.WriteHeader(404)
			return
		}
		b, e := io.ReadAll(io.LimitReader(r.Body, 4097))
		if e != nil || !bytes.Equal(data, b) {
			w.WriteHeader(404)
			return
		}
		echoes.Add(1)
		if _, e := w.Write(data); e != nil {
			t.Error("echo response")
		}
	}))
	echo.Config.ErrorLog = logger.StdLogger(logger.Discard)
	echo.Start()
	t.Cleanup(echo.Close)
	target := loopbackPort(t, echo)
	profile := appProfile(controlPort, target)
	src := &subSource{path: "/" + capability + "/observer.yaml"}
	t.Cleanup(src.clear)
	web := httptest.NewUnstartedServer(src)
	src.host = web.Listener.Addr().String()
	web.Config.ErrorLog = logger.StdLogger(logger.Discard)
	web.Config.ReadTimeout = 8 * time.Second
	web.Config.WriteTimeout = 8 * time.Second
	web.Config.IdleTimeout = 10 * time.Second
	web.Start()
	t.Cleanup(web.Close)
	sourcePort := loopbackPort(t, web)
	var step func(int, string, [32]byte)
	if android {
		fmt.Printf("BRIDGES profile=%d control=%d echo=%d relay=%d\n", sourcePort, controlPort, target, relayPort)
		defer func() {
			src.clear()
			fmt.Println("TEARDOWN remove_test_bindings")
			select {
			case <-ctx.Done():
			case <-time.After(65 * time.Second):
			}
		}()
	} else {
		var closeCore func()
		step, closeCore = runSubscriptionCore(t, ctx, sourcePort, controlPort, target, capability)
		defer closeCore()
	}
	refresh := func(i int, doc string, binding [32]byte) {
		t.Helper()
		src.offer(t, i, doc)
		fmt.Printf("READY stage=%d\n", i)
		if step != nil {
			step(i, doc, binding)
		}
		subWait(t, ctx, stageTime, "subscription refresh", func() bool { return src.count() == i+1 })
		fmt.Printf("FETCH stage=%d count=%d\n", i, src.count())
	}
	refresh(0, profile, [32]byte{})
	var phone string
	var addr netip.Addr
	var phoneKey key.NodePublic
	subWait(t, ctx, 55*time.Second, "isolated app join", func() bool {
		nodes := controller.AllNodes()
		if len(nodes) > 2 {
			t.Fatal("extra peer")
		}
		for _, n := range nodes {
			if string(n.StableID) == receiver.id {
				continue
			}
			if n.StableID == "" || !n.Hostinfo.Valid() || n.Hostinfo.Hostname() != deviceName || n.Key.IsZero() {
				t.Fatal("wrong app identity")
			}
			for _, p := range n.Addresses {
				if p.IsSingleIP() && p.Addr().Is4() && protocol.IsTailnetIP(p.Addr()) {
					addr = p.Addr()
					phone = string(n.StableID)
					phoneKey = n.Key
				}
			}
		}
		return len(nodes) == 2 && addr.IsValid()
	})
	lc, err := receiver.server.LocalClient()
	if err != nil {
		t.Fatal("receiver identity check")
	}
	identity := func() bool {
		peers := controller.AllNodes()
		if len(peers) != 2 {
			return false
		}
		st, err := lc.Status(ctx)
		if err != nil || st == nil || len(st.Peer) != 1 {
			return false
		}
		for _, p := range st.Peer {
			return p != nil && p.InNetworkMap && string(p.ID) == phone && p.PublicKey == phoneKey
		}
		return false
	}
	poll, end := context.WithTimeout(ctx, 20*time.Second)
	err = controller.AwaitNodeInMapRequest(poll, phoneKey)
	end()
	if err != nil {
		t.Fatal("app map missing")
	}
	subWait(t, ctx, 20*time.Second, "app identity", identity)
	exchangeOn := func(stage, port int) {
		t.Helper()
		before := echoes.Load()
		if !identity() || exchange(ctx, receiver.server, addr, port, data) != nil || echoes.Load() != before+1 {
			t.Fatalf("identity or round trip failed stage=%d port=%d nodes=%d", stage, port, len(controller.AllNodes()))
		}
		fmt.Printf("ECHO stage=%d port=%d verified=4096 same_identity=true\n", stage, port)
	}
	exchangeOn(0, 26481)
	exchangeOn(0, 26482)

	ns := protocol.NamespaceBinding{ServerURL: "http://" + receiver.ip.String() + ":8080", ServerNodeID: receiver.id, TailnetID: "labnet", LocalNodeID: "primary", InstanceID: "main", Channel: protocol.TransportModeSchemeATailnetHTTP}
	cfg := server.PrivateConfig{Namespace: ns, AgentID: "main", ReaderNodeID: "reader", AgentDigest: sha256.Sum256([]byte(rand.Text())), ReaderDigest: sha256.Sum256([]byte(rand.Text())), WhoIs: receiver.identify(t, phone)}
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "metrics.sqlite"))
	if err != nil {
		t.Fatal("test store")
	}
	t.Cleanup(func() {
		if db.Close() != nil {
			t.Error("test store cleanup")
		}
	})
	access, err := storage.OpenCollectorAccess(ctx, filepath.Join(t.TempDir(), "grants.sqlite"), server.WebScope(cfg))
	if err != nil {
		t.Fatal("test grants")
	}
	t.Cleanup(func() {
		if access.Close() != nil {
			t.Error("test grant cleanup")
		}
	})
	cfg.Collectors = access
	token, grant, err := ingest.IssueEmbedded(ns, receiver.ip.String(), phone)
	if err != nil {
		t.Fatal("issue isolated direct token")
	}
	defer token.Clear()
	defer grant.Bearer.Clear()
	pending, err := access.RequestMode(ctx, ns, phone, sha256.Sum256([]byte(grant.Bearer.Value())), time.Now(), protocol.AgentModeEmbedded)
	if err != nil || pending != "pending" || !ingest.EmbeddedCollector(grant.Agent) {
		t.Fatal("test grant not pending")
	}
	checkGrant := func(state string) {
		gs, err := access.List(ctx, time.Now(), true)
		if err != nil || len(gs) != 1 || gs[0].State != state || gs[0].NodeID != phone || gs[0].AgentID != grant.Agent || gs[0].InstanceID != grant.Namespace.InstanceID {
			t.Fatal("test grant binding mismatch")
		}
	}
	checkGrant("pending")
	if access.Decide(ctx, grant.Agent, "approve", time.Now()) != nil {
		t.Fatal("approve test grant")
	}
	checkGrant("active")
	h, err := server.NewPrivateHandler(db, cfg)
	if err != nil {
		t.Fatal("private handler")
	}
	// Count requests before authentication. Even a refused verification
	// or a malformed request is a failure for this negative control.
	var requests atomic.Uint32
	gate := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		h.ServeHTTP(w, r)
	})
	listen, err := receiver.server.Listen("tcp", ":8080")
	if err != nil {
		t.Fatal("test receiver listener")
	}
	srv := &http.Server{Handler: gate, ErrorLog: logger.StdLogger(logger.Discard), ReadTimeout: 12 * time.Second, WriteTimeout: 12 * time.Second, IdleTimeout: 15 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(listen) }()
	t.Cleanup(func() {
		stop, finish := context.WithTimeout(context.Background(), 5*time.Second)
		defer finish()
		if err := srv.Shutdown(stop); err != nil {
			t.Error("listener shutdown")
			if srv.Close() != nil {
				t.Error("close receiver")
			}
		}
		if !errors.Is(<-done, http.ErrServerClosed) {
			t.Error("test receiver stopped early")
		}
	})
	defer func() {
		fmt.Printf("END reads=%d nodes=%d requests=%d echoes=%d\n", src.count(), len(controller.AllNodes()), requests.Load(), echoes.Load())
	}()
	fragment := fmt.Sprintf("      enabled: true\n      mode: passive\n      transport: tailnet\n      server: %q\n      server_node_id: %q\n      server_tailnet_ip: %q\n      token: %q", ns.ServerURL, ns.ServerNodeID, receiver.ip.String(), token.Value())
	binding := sha256.Sum256([]byte(strings.Join([]string{ns.ServerURL, ns.ServerNodeID, receiver.ip.String(), token.Value()}, "\x00")))
	token.Clear()
	grant.Bearer.Clear()
	if strings.Count(profile, "      enabled: false") != 1 {
		t.Fatal("profile shape")
	}
	// testcontrol is deliberately ineligible for production Embedded writes.
	// Require positive evidence of the new profile before testing absence
	// of traffic. A failed import must not be mistaken for a refused server.
	enabled := strings.Replace(profile, "      enabled: false", fragment, 1)
	refresh(1, strings.Replace(enabled, ":26482", ":26483", 1), binding)
	fragment, enabled = "", ""
	delay := func(d time.Duration) {
		t.Helper()
		select {
		case <-time.After(d):
		case <-ctx.Done():
			t.Fatal("cancelled in observation window")
		}
	}
	delay(5 * time.Second)
	exchangeOn(1, 26481)
	exchangeOn(1, 26483)
	delay(35 * time.Second)
	if requests.Load() != 0 {
		t.Fatal("non-official control reached the receiver")
	}
	fmt.Println("RESTRICTED quiet_seconds=35 changed_port=26483 requests=0")
	refresh(2, profile, [32]byte{})
	delay(5 * time.Second)
	exchangeOn(2, 26481)
	exchangeOn(2, 26482)
	delay(35 * time.Second)
	disabled := requests.Load()
	if disabled != 0 {
		t.Fatal("unexpected delivery under a non-official control")
	}
	nodes, err := db.Nodes(ctx, ns.TailnetID)
	if err != nil || len(nodes) != 0 {
		t.Fatal("unexpected stored snapshot")
	}
	fmt.Println("DISABLED quiet_seconds=35 both_inbounds=true stored=0")
	checkGrant("active")
	if access.Decide(ctx, grant.Agent, "revoke", time.Now()) != nil {
		t.Fatal("revoke direct grant")
	}
	checkGrant("revoked")
	first, _, ok := strings.Cut(profile, "      - name: second\n")
	_, rest, more := strings.Cut(profile, "proxy-groups:\n")
	if !ok || !more {
		t.Fatal("inbound profile shape")
	}
	refresh(3, first+"proxy-groups:\n"+rest, [32]byte{})
	delay(5 * time.Second)
	exchangeOn(3, 26481)
	before := echoes.Load()
	for n := 0; n < 2; n++ {
		limited, finish := context.WithTimeout(ctx, 6*time.Second)
		conn, err := receiver.server.Dial(limited, "tcp", net.JoinHostPort(addr.String(), "26482"))
		finish()
		if conn != nil {
			if conn.Close() != nil {
				t.Error("unexpected socket close")
			}
			t.Fatal("removed inbound still accepts TCP")
		}
		if err == nil || ctx.Err() != nil || echoes.Load() != before {
			t.Fatal("inconclusive removed inbound check")
		}
	}
	exchangeOn(3, 26481)
	if !identity() || requests.Load() != disabled || echoes.Load() != 8 || src.count() != 4 {
		t.Fatal("unexpected activity after refresh")
	}
	fmt.Println("REMOVED unreachable=26482 retained=26481 same_identity=true grant=revoked")
	if handset != nil {
		checkAndroidRestart(t, ctx, handset, receiver, addr, identity, echoes.Load, exchangeOn)
		if requests.Load() != 0 || echoes.Load() != 10 || src.count() != 4 {
			t.Fatal("unexpected delivery, echo or fetch during phone restart")
		}
		checkGrant("revoked")
		fmt.Println("RESTART verified=true retained=26481 removed=26482 identity_unchanged=true fetches=4")
	}
}

// Only the new test application's verified UID may be stopped. The USB
// launcher owns that action. Require both its receipt and the independent
// TCP result before asking for a cold start.
func checkAndroidRestart(t *testing.T, ctx context.Context, handset *bufio.Reader, receiver labPeer, addr netip.Addr, identity func() bool, echoes func() int32, exchangeOn func(int, int)) {
	t.Helper()
	signal := func(command, want string) {
		t.Helper()
		fmt.Println("LIFECYCLE", command)
		done := make(chan bool, 1)
		go func() {
			b, err := handset.ReadSlice('\n')
			ok := err == nil && strings.TrimSpace(string(b)) == want
			clear(b)
			done <- ok
		}()
		select {
		case ok := <-done:
			if !ok {
				t.Fatal("missing phone transition receipt")
			}
		case <-time.After(50 * time.Second):
			t.Fatal("phone transition deadline")
		case <-ctx.Done():
			t.Fatal("phone restart canceled")
		}
	}
	noEcho := func(port int) {
		t.Helper()
		before := echoes()
		limited, stop := context.WithTimeout(ctx, 6*time.Second)
		c, err := receiver.server.Dial(limited, "tcp", net.JoinHostPort(addr.String(), fmt.Sprint(port)))
		stop()
		if c != nil {
			if c.Close() != nil {
				t.Error("close unexpected inbound connection")
			}
			t.Fatal("unexpected inbound connection")
		}
		if err == nil || ctx.Err() != nil || echoes() != before {
			t.Fatal("inconclusive stopped inbound")
		}
	}
	signal("STOP", "stopped")
	noEcho(26481)
	signal("REOPEN", "restarted")
	subWait(t, ctx, 20*time.Second, "same phone identity after restart", identity)
	exchangeOn(4, 26481)
	noEcho(26482)
	exchangeOn(4, 26481)
}
