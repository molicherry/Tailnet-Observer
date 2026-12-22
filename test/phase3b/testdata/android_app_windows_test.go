//go:build windows && integration && androidapp && ts_omit_logtail

// Run this fixture on Windows, separately from the real Android app. Four
// temporary ADB reverse bindings bridge the two devices in the mobile cases.
// No production tenant, login key, subscription or app-private file is used.
package mobileapp_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"tailscale.com/derp/derpserver"
	"tailscale.com/ipn/store/mem"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/key"
	"tailscale.com/types/logger"
)

const deviceName = "observer-app-3b"

func loopbackPort(t *testing.T, s *httptest.Server) int {
	t.Helper()
	addr := s.Listener.Addr().(*net.TCPAddr)
	if !addr.IP.Equal(net.IPv4(127, 0, 0, 1)) || addr.Port < 1024 {
		t.Fatal("isolated local listener unavailable")
	}
	return addr.Port
}

func appProfile(control, target int) string {
	return fmt.Sprintf(`mode: rule
allow-lan: false
log-level: silent
proxies:
  - name: ObserverApp
    type: tailscale
    hostname: observer-app-3b
    ephemeral: true
    accept-routes: false
    control-url: "http://127.0.0.1:%d"
    observer:
      enabled: false
    inbounds:
      - name: first
        network: tcp
        listen: ":26481"
        target: "127.0.0.1:%d"
        max-connections: 2
        idle-timeout: 12
      - name: second
        network: tcp
        listen: ":26482"
        target: "127.0.0.1:%d"
        max-connections: 2
        idle-timeout: 12
proxy-groups:
  - name: LabOnly
    type: select
    proxies:
      - DIRECT
      - ObserverApp
rules:
  - MATCH,DIRECT
`, control, target, target)
}

func TestIsolatedMobileApp(t *testing.T) {
	runLab(t, "MOBILE", false)
}

// Exercise both sides on the workstation first. This proves only that the
// fixtures, identity checks and synthetic requests work. No Android claim.
func TestMobileFixtureSelfCheck(t *testing.T) {
	runLab(t, "FIXTURE", false)
}

// TestMobileStagedCore is the workstation integration control using the
// pinned FlClash parser and real patched outbound in a separate process.
func TestMobileStagedCore(t *testing.T) {
	runLab(t, "STAGED", false)
}

func TestMobileStagedLimits(t *testing.T) {
	runLab(t, "STAGED", true)
}

func TestMobileStagedReload(t *testing.T) {
	runReload(t, nil, false)
}

func TestMobileStagedActiveReload(t *testing.T) {
	runReload(t, nil, true)
}

func runReload(t *testing.T, device deviceCommand, hold bool) {
	t.Helper()
	runLabWithDevice(t, "RELOAD", false, device, hold)
	if !t.Failed() {
		fmt.Println("RELOAD verified=8 one_remote_peer=true shutdown=confirmed")
	}
}

// TestIsolatedMobileLimits requires the same dedicated, approved app as
// TestIsolatedMobileApp. It never starts a device or changes a VPN setting.
func TestIsolatedMobileLimits(t *testing.T) {
	runLab(t, "MOBILE", true)
}

func runLab(t *testing.T, label string, limits bool) {
	t.Helper()
	runLabWithDevice(t, label, limits, nil, false)
}

// Device execution is supplied only by the opt-in USB test. The normal
// workstation suite cannot turn into a phone test via the environment.
type deviceCommand func(context.Context, [4]int) *exec.Cmd

// The echo handler waits only after matching all 4096 bytes. The test
// goroutine commits the next profile before the handler can send a byte.
type pendingEcho struct {
	sequence int32
	release  chan struct{}
}

func exchangeDuringReload(ctx context.Context, seq int, pending <-chan pendingEcho, call func(context.Context) error, commit func()) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- call(ctx) }()
	select {
	case h := <-pending:
		if h.sequence != int32(seq) || h.release == nil {
			return errors.New("unexpected held request")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		commit()
		close(h.release)
	case err := <-result:
		return errors.Join(errors.New("exchange finished before reload"), err)
	case <-ctx.Done():
		return fmt.Errorf("waiting for held request: %w", ctx.Err())
	}
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return fmt.Errorf("waiting for held response: %w", ctx.Err())
	}
}

func TestMobileActiveReloadGuards(t *testing.T) {
	for _, test := range []struct {
		name string
		seq  int32
		want bool
	}{
		{"early_response", 0, false},
		{"wrong_sequence", 4, false},
		{"response_lost", 2, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			pending := make(chan pendingEcho)
			done := make(chan struct{})
			call := func(c context.Context) error {
				defer close(done)
				if test.seq == 0 {
					return nil
				}
				h := pendingEcho{test.seq, make(chan struct{})}
				select {
				case pending <- h:
				case <-c.Done():
					return c.Err()
				}
				select {
				case <-h.release:
					return io.ErrUnexpectedEOF
				case <-c.Done():
					return c.Err()
				}
			}
			committed := false
			err := exchangeDuringReload(ctx, 2, pending, call, func() { committed = true })
			if err == nil || committed != test.want || (test.want && !errors.Is(err, io.ErrUnexpectedEOF)) {
				t.Fatal("broken exchange accepted or wrong commit order")
			}
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("interrupted exchange did not exit")
			}
		})
	}
}

func runLabWithDevice(t *testing.T, label string, limits bool, device deviceCommand, hold bool) {
	t.Helper()
	if (device != nil || hold) && (label != "RELOAD" || limits) {
		t.Fatal("device or pending request outside reload fixture")
	}
	for _, name := range []string{"TS_AUTHKEY", "TS_AUTH_KEY", "TS_CONTROL_URL", "TS_CLIENT_ID", "TS_CLIENT_SECRET", "TS_ID_TOKEN", "TS_AUDIENCE"} {
		t.Setenv(name, "")
	}
	budget := 90 * time.Second
	if label == "MOBILE" {
		budget = 12 * time.Minute
	}
	ctx, cancel := context.WithTimeout(t.Context(), budget)
	defer cancel()
	// STUN disabled. Only this loopback DERP is present in the disposable
	// control map, with the exact certificate pinned for both test peers.
	relay := derpserver.New(key.NewNode(), logger.Discard)
	defer relay.Close()
	relayHTTP := httptest.NewUnstartedServer(derpserver.Handler(relay))
	relayHTTP.Config.ErrorLog = logger.StdLogger(logger.Discard)
	relayHTTP.StartTLS()
	defer relayHTTP.Close()
	relayPort := loopbackPort(t, relayHTTP)
	pin := sha256.Sum256(relayHTTP.Certificate().Raw)
	dm := &tailcfg.DERPMap{Regions: map[tailcfg.DERPRegionID]*tailcfg.DERPRegion{
		1: {RegionID: 1, RegionCode: "lab", Nodes: []*tailcfg.DERPNode{{
			Name: "lab1", RegionID: 1, HostName: "127.0.0.1", IPv4: "127.0.0.1", IPv6: "none",
			STUNPort: -1, DERPPort: relayPort, CertName: fmt.Sprintf("sha256-raw:%x", pin),
		}}},
	}}
	controller := &testcontrol.Server{DERPMap: dm, Logf: logger.Discard, CollectServices: "false"}
	ctl := httptest.NewUnstartedServer(controller)
	ctl.Config.ErrorLog = logger.StdLogger(logger.Discard)
	controller.HTTPTestServer = ctl
	ctl.Start()
	defer ctl.Close()
	controlPort := loopbackPort(t, ctl)
	peer := &tsnet.Server{ControlURL: ctl.URL, Hostname: "observer-app-caller", Dir: t.TempDir(), Store: new(mem.Store),
		Ephemeral: true, Logf: logger.Discard, UserLogf: logger.Discard}
	defer func() {
		if err := peer.Close(); err != nil {
			t.Error("test peer close")
		}
	}()
	boot, stop := context.WithTimeout(ctx, 45*time.Second)
	self, err := peer.Up(boot)
	stop()
	if err != nil || self == nil || self.Self == nil || self.Self.ID == "" || self.BackendState != "Running" || len(controller.AllNodes()) != 1 {
		t.Fatal("local peer startup")
	}
	var downloads, exchanges, requests, active atomic.Int32
	var pending chan pendingEcho
	if hold {
		pending = make(chan pendingEcho)
	}
	challenge := make([]byte, 4096)
	if _, err := rand.Read(challenge); err != nil {
		t.Fatal("synthetic payload")
	}
	echo := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		active.Add(1)
		defer active.Add(-1)
		if r.URL.RequestURI() != "/echo" || r.Method != http.MethodPost || r.ContentLength != int64(len(challenge)) {
			http.NotFound(w, r)
			return
		}
		b, err := io.ReadAll(io.LimitReader(r.Body, 4097))
		if err != nil || !bytes.Equal(b, challenge) {
			http.NotFound(w, r)
			return
		}
		if pending != nil && (n == 2 || n == 4 || n == 6) {
			h := pendingEcho{sequence: n, release: make(chan struct{})}
			select {
			case pending <- h:
			case <-r.Context().Done():
				return
			case <-ctx.Done():
				return
			}
			select {
			case <-h.release:
			case <-r.Context().Done():
				return
			case <-ctx.Done():
				return
			}
		}
		if n, err := w.Write(challenge); err == nil && n == len(challenge) {
			exchanges.Add(1)
		}
	}))
	echo.Config.ReadHeaderTimeout = 5 * time.Second
	echo.Config.ReadTimeout = 30 * time.Second
	echo.Config.WriteTimeout = 30 * time.Second
	echo.Start()
	defer echo.Close()
	defer echo.CloseClientConnections()
	// Unblock a pending reply before server teardown, including failed steps.
	defer cancel()
	echoPort := loopbackPort(t, echo)
	profile := appProfile(controlPort, echoPort)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/observer.yaml" || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/yaml")
		w.Header().Set("Content-Disposition", "attachment; filename=ObserverLab.yaml")
		if n, err := io.WriteString(w, profile); err == nil && n == len(profile) {
			fmt.Printf("%s profile_reads=%d\n", label, downloads.Add(1))
		}
	}))
	defer source.Close()
	sourcePort := loopbackPort(t, source)
	var exited <-chan struct{}
	var apply func(int)
	switch label {
	case "FIXTURE":
		cleanup := startLocalControl(t, ctx, ctl.URL, source.URL, profile, echo.Config.Handler)
		defer cleanup()
	case "STAGED", "RELOAD":
		ports := [4]int{sourcePort, controlPort, echoPort, relayPort}
		done, step, cleanup := startStagedCore(t, ctx, ports, profile, label == "RELOAD", device)
		exited = done
		defer cleanup()
		if label == "RELOAD" {
			apply = step
			apply(0)
		}
	case "MOBILE":
		// Keep the fixture endpoints alive while the operator removes the
		// reverse bindings. A disconnected target can stall unrelated ADB
		// commands while the app is reconnecting. The exchanges finish before
		// teardown. Always respect test cancellation.
		defer func() {
			fmt.Printf("MOBILE detach_now=true teardown_seconds=90 failed=%t\n", t.Failed())
			select {
			case <-ctx.Done():
				t.Error("device teardown window interrupted")
			case <-time.After(90 * time.Second):
			}
		}()
		fmt.Printf("MOBILE local_profile=%d control=%d relay=%d echo=%d\n", sourcePort, controlPort, relayPort, echoPort)
	}
	var address netip.Addr
	var id tailcfg.StableNodeID
	var nodeKey key.NodePublic
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for !address.IsValid() {
		select {
		case <-exited:
			t.Fatal("staged core exited before joining")
		case <-ctx.Done():
			t.Fatal("no authorized app peer")
		case <-tick.C:
		}
		nodes := controller.AllNodes()
		if len(nodes) > 2 {
			t.Fatal("unexpected additional peer")
		}
		if len(nodes) != 2 {
			continue
		}
		for _, n := range nodes {
			if n.StableID == self.Self.ID {
				continue
			}
			if n.StableID == "" || !n.Hostinfo.Valid() || n.Hostinfo.Hostname() != deviceName || downloads.Load() == 0 {
				t.Fatal("unexpected test node")
			}
			for _, prefix := range n.Addresses {
				if prefix.IsSingleIP() && prefix.Addr().Is4() && netip.MustParsePrefix("100.64.0.0/10").Contains(prefix.Addr()) {
					address, id, nodeKey = prefix.Addr(), n.StableID, n.Key
				}
			}
		}
	}
	fmt.Println(label, "nodes=2 remote_identity=confirmed")
	lc, err := peer.LocalClient()
	if err != nil {
		t.Fatal("private peer client")
	}
	wait, release := context.WithTimeout(ctx, 30*time.Second)
	defer release()
	// testcontrol does not report per-peer Online. Require a live map poll,
	// plus the exact key and stable ID in the caller's own network map.
	if err := controller.AwaitNodeInMapRequest(wait, nodeKey); err != nil {
		t.Fatal("remote map poll missing")
	}
	for {
		select {
		case <-wait.Done():
			t.Fatal("phone not visible")
		case <-tick.C:
		}
		st, err := lc.Status(wait)
		if err != nil || st == nil || len(st.Peer) != 1 {
			continue
		}
		ready := false
		for _, p := range st.Peer {
			ready = p != nil && p.ID == id && p.PublicKey == nodeKey && p.InNetworkMap
		}
		if ready {
			break
		}
	}
	fmt.Println(label, "remote_map=confirmed")
	count := 4
	if apply != nil {
		count = 8
	}
	for i := 0; i < count; i++ {
		port := 26481 + i%2
		if apply != nil && !hold && i > 0 && i%2 == 0 {
			apply(i / 2)
		}
		var measurement *atomic.Int64
		if apply != nil {
			measurement = new(atomic.Int64)
		}
		call := func(c context.Context) error {
			return timedExchange(c, peer, address, port, challenge, measurement)
		}
		started := time.Now()
		var exchangeErr error
		crosses := hold && i%2 == 1 && i < 7
		if crosses {
			exchangeErr = exchangeDuringReload(ctx, i+1, pending, call, func() {
				apply((i + 1) / 2)
				if requests.Load() != int32(i+1) || exchanges.Load() != int32(i) || active.Load() < 1 {
					t.Fatal("request did not stay pending through profile commit")
				}
			})
		} else {
			exchangeErr = call(ctx)
		}
		if exchangeErr != nil {
			t.Fatalf("round %d: %v", i+1, exchangeErr)
		}
		if exchanges.Load() != int32(i+1) || len(controller.AllNodes()) != 2 {
			t.Fatal("echo count or node count mismatch")
		}
		fmt.Printf("%s exchange=%d listen=%d echo_bytes=4096 elapsed_ms=%d\n", label, i+1, port, time.Since(started).Milliseconds())
		if measurement != nil {
			d := time.Duration(measurement.Load())
			if d <= 0 || d >= 12*time.Second {
				t.Fatal("missing or overdue fresh dial")
			}
			fmt.Printf("RELOAD round=%d rule=%d dial_us=%d\n", i/2, i%2, d.Microseconds())
			matched := false
			for _, n := range controller.AllNodes() {
				if n.StableID == id && n.Key == nodeKey {
					matched = true
				}
			}
			if !matched || downloads.Load() != 1 || requests.Load() != int32(i+1) {
				t.Fatal("identity or request history changed")
			}
			if crosses {
				fmt.Printf("HANDOFF exchange=%d applied=%d pending_at_commit=true echo_verified=true\n", i+1, (i+1)/2)
			}
		}
	}
	if apply != nil {
		apply(4)
		return
	}
	if limits {
		if requests.Load() != 4 || downloads.Load() != 1 {
			t.Fatal("unexpected initial request count")
		}
		checkLimits(t, ctx, peer, address, challenge, &requests, &active, &exchanges)
		nodes := controller.AllNodes()
		if len(nodes) != 2 || downloads.Load() != 1 {
			t.Fatal("membership or profile changed during limit test")
		}
		matched := false
		for _, n := range nodes {
			if n.StableID == id && n.Key == nodeKey {
				matched = true
			}
		}
		if !matched {
			t.Fatal("mobile identity changed")
		}
		fmt.Println(label, "limit=2 overflow_reached_target=false idle_released=2 control_port_ok=true reused=true")
	}
	fmt.Println(label, "verified=4 one_remote_peer=true")
}

func pinnedMobileCore(t *testing.T, name string) (string, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal("fixture location")
	}
	file := filepath.Join(filepath.Dir(exe), name)
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatal("staged core missing")
	}
	f, err := os.Open(file)
	if err != nil {
		t.Fatal("staged core unreadable")
	}
	hash := sha256.New()
	_, err = io.Copy(hash, f)
	digest := fmt.Sprintf("%x", hash.Sum(nil))
	if errors.Join(err, f.Close()) != nil || digest != os.Getenv("OBSERVER_TEST_STAGED_SHA256") {
		t.Fatal("staged core digest")
	}
	return file, digest
}

// Only an explicitly pinned sibling test binary can receive the local
// profile. After the port numbers and digest, only the reload case accepts
// five ordered single-byte signals. No endpoint or secret is sent back.
func startStagedCore(t *testing.T, ctx context.Context, ports [4]int, profile string, reload bool, device deviceCommand) (<-chan struct{}, func(int), func()) {
	t.Helper()
	child, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	var cmd *exec.Cmd
	if device != nil {
		cmd = device(child, ports)
	} else {
		file, _ := pinnedMobileCore(t, "mobile-core-3b.test.exe")
		test := "TestObserverMobileStage"
		if reload {
			test = "TestObserverMobileReload"
		}
		cmd = exec.CommandContext(child, file, "-test.run=^"+test+"$", "-test.timeout=105s")
	}
	cmd.Dir = t.TempDir()
	input, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		t.Fatal("staged input")
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		if e := input.Close(); e != nil {
			t.Error("staged input close")
		}
		t.Fatal("staged output")
	}
	if cmd.Start() != nil {
		cancel()
		if err := errors.Join(input.Close(), output.Close()); err != nil {
			t.Error("staged close")
		}
		t.Fatal("staged process")
	}
	done := make(chan struct{})
	var exitErr error
	var cleanupFailed, cacheLocked bool
	events := make(chan int, 5)
	go func() {
		defer close(done)
		scanner := bufio.NewScanner(output)
		n := 0
		for scanner.Scan() {
			line := scanner.Text()
			// Do not forward the core's output, which may contain paths.
			if strings.Contains(line, "TempDir RemoveAll cleanup:") {
				cleanupFailed = true
				cacheLocked = strings.Contains(line, "cache.db")
			}
			if !strings.HasPrefix(line, "OBSERVER_RELOAD ") {
				continue
			}
			if !reload || n >= cap(events) || line != "OBSERVER_RELOAD "+strconv.Itoa(n) {
				exitErr = errors.New("unexpected reload receipt")
				cancel()
				break
			}
			events <- n
			n++
		}
		if scanner.Err() != nil || reload && n != cap(events) {
			exitErr = errors.New("incomplete staged output")
			cancel()
		}
		exitErr = errors.Join(exitErr, cmd.Wait())
	}()
	step := func(round int) {
		t.Helper()
		if n, err := input.Write([]byte{byte(round)}); !reload || err != nil || n != 1 {
			t.Fatal("reload input")
		}
		select {
		case got := <-events:
			if got != round {
				t.Fatal("reload order")
			}
		case <-done:
			t.Fatal("reload exited early")
		case <-ctx.Done():
			t.Fatal("reload deadline")
		}
	}
	cleanup := func() {
		defer cancel()
		if err := input.Close(); err != nil {
			t.Error("staged close")
		}
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("staged outbound did not stop")
			cancel()
			<-done
		}
		if exitErr != nil {
			switch {
			case cacheLocked:
				t.Error("staged cache cleanup failed")
			case cleanupFailed:
				t.Error("staged temporary directory cleanup failed")
			default:
				var ex *exec.ExitError
				if errors.As(exitErr, &ex) {
					t.Errorf("staged process failed (exit %d)", ex.ExitCode())
				} else {
					t.Error("staged output failed")
				}
			}
		}
	}
	if _, err := fmt.Fprintf(input, "%d %d %d %x\n", ports[0], ports[1], ports[2], sha256.Sum256([]byte(profile))); err != nil {
		cleanup()
		t.Fatal("staged setup")
	}
	return done, step, cleanup
}

func startLocalControl(t *testing.T, ctx context.Context, control, source, profile string, echo http.Handler) func() {
	t.Helper()
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, source+"/observer.yaml", nil)
	if err != nil {
		t.Fatal("profile request")
	}
	tr := &http.Transport{DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	reply, err := tr.RoundTrip(r)
	if err != nil {
		t.Fatal("profile read")
	}
	got, err := io.ReadAll(io.LimitReader(reply.Body, int64(len(profile)+1)))
	if errors.Join(err, reply.Body.Close()) != nil || reply.StatusCode != 200 || string(got) != profile {
		t.Fatal("profile mismatch")
	}
	s := &tsnet.Server{ControlURL: control, Hostname: deviceName, Dir: t.TempDir(), Store: new(mem.Store),
		Ephemeral: true, Logf: logger.Discard, UserLogf: logger.Discard}
	var servers []*http.Server
	var results []chan error
	closeAll := func() {
		for i, srv := range servers {
			if err := srv.Close(); err != nil {
				t.Error("fixture server close")
			}
			if err := <-results[i]; !errors.Is(err, http.ErrServerClosed) {
				t.Error("fixture serve failed")
			}
		}
		if err := s.Close(); err != nil {
			t.Error("fixture node close")
		}
	}
	started := false
	defer func() {
		if !started {
			closeAll()
		}
	}()
	if _, err := s.Up(ctx); err != nil {
		t.Fatal("fixture startup")
	}
	for _, port := range []string{":26481", ":26482"} {
		ln, err := s.Listen("tcp", port)
		if err != nil {
			t.Fatal("fixture listen")
		}
		srv := &http.Server{Handler: echo, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 8 * time.Second, WriteTimeout: 8 * time.Second}
		result := make(chan error, 1)
		servers = append(servers, srv)
		results = append(results, result)
		go func() { result <- srv.Serve(ln) }()
	}
	started = true
	return closeAll
}

func exchange(ctx context.Context, peer *tsnet.Server, target netip.Addr, port int, data []byte) error {
	return timedExchange(ctx, peer, target, port, data, nil)
}

func timedExchange(ctx context.Context, peer *tsnet.Server, target netip.Addr, port int, data []byte, measurement *atomic.Int64) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(call context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp" || addr != "synthetic.invalid:80" {
			return nil, errors.New("invalid test request")
		}
		if measurement != nil {
			if !measurement.CompareAndSwap(0, -1) {
				return nil, errors.New("duplicate dial")
			}
			dial, stop := context.WithTimeout(ctx, 12*time.Second)
			defer stop()
			start := time.Now()
			c, err := peer.Dial(dial, "tcp", net.JoinHostPort(target.String(), strconv.Itoa(port)))
			measurement.Store(int64(time.Since(start)))
			return c, err
		}
		return peer.Dial(call, "tcp", net.JoinHostPort(target.String(), strconv.Itoa(port)))
	}}
	defer tr.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://synthetic.invalid/echo", bytes.NewReader(data))
	if err != nil {
		return errors.New("request construction")
	}
	res, err := tr.RoundTrip(req)
	if err != nil {
		return errors.New("test connection or exchange failed")
	}
	payload, err := io.ReadAll(io.LimitReader(res.Body, 4097))
	if errors.Join(err, res.Body.Close()) != nil || res.StatusCode != 200 || !bytes.Equal(payload, data) {
		return errors.New("unexpected synthetic response")
	}
	return nil
}

// The test target acknowledges a valid HTTP header with 100 Continue and
// then waits for the body. This proves each slot is occupied at the real
// target, unlike a successful TCP handshake with the user's netstack.
const holdHeader = "POST /echo HTTP/1.1\r\nHost: synthetic.invalid\r\nContent-Length: 4096\r\nExpect: 100-continue\r\nConnection: close\r\n\r\n"

type heldRequest struct {
	net.Conn
	sent time.Time
}

func startHeader(t *testing.T, ctx context.Context, peer *tsnet.Server, addr netip.Addr) heldRequest {
	t.Helper()
	call, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c, err := peer.Dial(call, "tcp", net.JoinHostPort(addr.String(), "26481"))
	if err != nil {
		t.Fatal("limit test did not establish a TCP connection")
	}
	closed := make(chan error, 1)
	finish := context.AfterFunc(ctx, func() { closed <- c.Close() })
	t.Cleanup(func() {
		if finish() {
			closed <- c.Close()
		}
		if err := <-closed; err != nil && !errors.Is(err, net.ErrClosed) {
			t.Error("test socket close")
		}
	})
	stamp := time.Now()
	if c.SetDeadline(stamp.Add(5*time.Second)) != nil {
		t.Fatal("test socket deadline")
	}
	n, err := io.WriteString(c, holdHeader)
	if err != nil || n != len(holdHeader) {
		t.Fatal("could not submit complete request header")
	}
	return heldRequest{c, stamp}
}

func remoteClose(err error) bool {
	if err == nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET) {
		return true
	}
	// The user-mode network stack reports a plain reset in net.OpError.
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "read" && !op.Timeout() && op.Err != nil && op.Err.Error() == "connection reset by peer"
}

func closeDelay(c heldRequest) (time.Duration, bool) {
	var b [1]byte
	n, err := c.Read(b[:])
	return time.Since(c.sent), n == 0 && remoteClose(err)
}

func checkLimits(t *testing.T, ctx context.Context, peer *tsnet.Server, addr netip.Addr, data []byte, requests, active, exchanges *atomic.Int32) {
	t.Helper()
	const interim = "HTTP/1.1 100 Continue\r\n\r\n"
	type observation struct {
		elapsed time.Duration
		closed  bool
	}
	released := make(chan observation, 2)
	ctx, stopConnections := context.WithCancel(ctx)
	var readers sync.WaitGroup
	defer func() {
		stopConnections()
		readers.Wait()
	}()
	for i := 0; i < 2; i++ {
		r := startHeader(t, ctx, peer, addr)
		var head [len(interim)]byte
		if _, err := io.ReadFull(r, head[:]); err != nil || string(head[:]) != interim {
			t.Fatal("waiting request did not reach target")
		}
		if r.SetDeadline(r.sent.Add(18*time.Second)) != nil {
			t.Fatal("held deadline")
		}
		readers.Go(func() {
			d, ok := closeDelay(r)
			released <- observation{d, ok}
		})
	}
	if requests.Load() != 6 || active.Load() != 2 {
		t.Fatal("two request slots not occupied")
	}
	extra := startHeader(t, ctx, peer, addr)
	delay, closed := closeDelay(extra)
	if !closed || ctx.Err() != nil || requests.Load() != 6 || active.Load() != 2 {
		t.Fatal("third request was not closed before the target")
	}
	fmt.Printf("LIMIT held=2 overflow_closed_ms=%d initial_target_requests=6\n", delay.Milliseconds())
	if err := exchange(ctx, peer, addr, 26482, data); err != nil || requests.Load() != 7 || exchanges.Load() != 5 || active.Load() != 2 {
		t.Fatal("other port failed with two occupied slots")
	}
	for i := 0; i < 2; i++ {
		select {
		case result := <-released:
			fmt.Printf("LIMIT idle_close_ms=%d remote_closed=%t\n", result.elapsed.Milliseconds(), result.closed)
			if !result.closed || ctx.Err() != nil || result.elapsed < 12*time.Second || result.elapsed >= 18*time.Second {
				t.Fatal("idle connection was not closed remotely in the expected window")
			}
		case <-ctx.Done():
			t.Fatal("cancelled while waiting for idle closure")
		}
	}
	wait, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for active.Load() != 0 {
		select {
		case <-wait.Done():
			t.Fatal("held requests still present on target")
		case <-tick.C:
		}
	}
	if err := exchange(ctx, peer, addr, 26481, data); err != nil || requests.Load() != 8 || exchanges.Load() != 6 {
		t.Fatal("released port did not pass a new exchange")
	}
}
