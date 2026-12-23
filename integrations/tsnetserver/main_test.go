package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/ipn/store/mem"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
	"tailscale.com/types/persist"
)

const remote = "100.64.0.3:4321"

type fakeClient struct {
	self *ipnstate.Status
	peer *apitype.WhoIsResponse
	err  error
}

func (f *fakeClient) StatusWithoutPeers(ctx context.Context) (*ipnstate.Status, error) {
	return f.self, ctx.Err()
}

func (f *fakeClient) WhoIs(ctx context.Context, addr string) (*apitype.WhoIsResponse, error) {
	if _, ok := ctx.Deadline(); !ok || addr != remote {
		return nil, errors.New("missing timeout or wrong address")
	}
	return f.peer, f.err
}

func fixture() (*fakeClient, settings) {
	client := &fakeClient{
		self: &ipnstate.Status{
			BackendState: "Running", Self: &ipnstate.PeerStatus{ID: "srv", InNetworkMap: true},
			CurrentTailnet: &ipnstate.TailnetStatus{StableID: "tn"},
			TailscaleIPs:   []netip.Addr{netip.MustParseAddr("100.64.0.1")},
		},
		peer: &apitype.WhoIsResponse{
			Node: &tailcfg.Node{StableID: "reader", Hostinfo: (&tailcfg.Hostinfo{}).View(),
				Addresses: []netip.Prefix{netip.MustParsePrefix("100.64.0.3/32")}},
			UserProfile: &tailcfg.UserProfile{},
		},
	}
	return client, settings{
		Namespace: protocol.NamespaceBinding{
			ServerNodeID: "srv", LocalNodeID: "sender", TailnetID: "tn", InstanceID: "inst",
			ServerURL: "http://100.64.0.1:8080", Channel: protocol.TransportModeSchemeATailnetHTTP,
		},
		AgentID: "agent", ReaderNodeID: "reader",
		AgentHash:  fmt.Sprintf("%x", sha256.Sum256([]byte("test-agent"))),
		ReaderHash: fmt.Sprintf("%x", sha256.Sum256([]byte("test-reader"))),
	}
}

func writeConfig(t *testing.T, s settings, extra string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), append(b, extra...), 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPrivateHandlerRevalidatesIdentity(t *testing.T) {
	client, s := fixture()
	root := writeConfig(t, s, "")
	cfg, err := loadConfig(root)
	if err != nil || cfg.port != "8080" || cfg.tls != nil {
		t.Fatalf("scheme A configuration: %v", err)
	}
	db, err := storage.Open(t.Context(), filepath.Join(root, "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	h, err := server.NewPrivateHandler(db, cfg.grant)
	if err != nil {
		t.Fatal(err)
	}
	cfg.identity.client = client
	for _, test := range []struct {
		name   string
		change func(*fakeClient)
		want   int
	}{
		{"allowed", func(*fakeClient) {}, http.StatusOK},
		{"unexpected stable ID", func(f *fakeClient) { f.peer.Node.StableID = "other" }, http.StatusForbidden},
		{"shared in", func(f *fakeClient) { f.peer.Node.Sharer = 42 }, http.StatusForbidden},
		{"shared out", func(f *fakeClient) { f.peer.Node.Hostinfo = (&tailcfg.Hostinfo{ShareeNode: true}).View() }, http.StatusForbidden},
		{"missing hostinfo", func(f *fakeClient) { f.peer.Node.Hostinfo = tailcfg.HostinfoView{} }, http.StatusForbidden},
		{"different tailnet", func(f *fakeClient) { f.peer.Node.StableTailnetID = "other" }, http.StatusForbidden},
		{"expired", func(f *fakeClient) { f.peer.Node.Expired = true }, http.StatusForbidden},
		{"subnet", func(f *fakeClient) { f.peer.Node.Addresses[0] = netip.MustParsePrefix("100.64.0.0/24") }, http.StatusForbidden},
		{"other address", func(f *fakeClient) { f.peer.Node.Addresses[0] = netip.MustParsePrefix("100.64.0.4/32") }, http.StatusForbidden},
		{"lost local status", func(f *fakeClient) { f.self = nil }, http.StatusForbidden},
		{"local IP changed", func(f *fakeClient) { f.self.TailscaleIPs[0] = netip.MustParseAddr("100.64.0.2") }, http.StatusForbidden},
		{"local ID changed", func(f *fakeClient) { f.self.Self.ID = "other" }, http.StatusForbidden},
		{"local tailnet changed", func(f *fakeClient) { f.self.CurrentTailnet.StableID = "other" }, http.StatusForbidden},
		{"unknown peer", func(f *fakeClient) { f.peer = nil }, http.StatusForbidden},
		{"failed lookup", func(f *fakeClient) { f.err = errors.New("sensitive detail") }, http.StatusForbidden},
	} {
		t.Run(test.name, func(t *testing.T) {
			fresh, _ := fixture()
			*client = *fresh
			test.change(client)
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, s.Namespace.ServerURL+"/api/v1/nodes", nil)
			req.RemoteAddr = remote
			req.Header.Set("X-Forwarded-For", "100.64.0.4")
			req.Header.Set("Authorization", "Bearer test-reader")
			res := httptest.NewRecorder()
			h.ServeHTTP(res, req)
			if res.Code != test.want || strings.Contains(res.Body.String(), "sensitive detail") {
				t.Errorf("status %d, want %d", res.Code, test.want)
			}
		})
	}
}

func TestSchemeCRequiresPrivateIdentity(t *testing.T) {
	client, s := fixture()
	s.Namespace.Channel = protocol.TransportModeSchemeCPublicDomainHTTPS
	s.Namespace.ServerURL = "https://example.invalid"
	v := verifier{client: client, ns: s.Namespace}
	if id, err := v.whoIs(t.Context(), remote); err != nil || id != "reader" {
		t.Fatal("failed to confirm private scheme C peer")
	}
	for _, src := range []string{"192.0.2.1:123", "127.0.0.1:8080", "198.18.1.1:123", "100.64.0.3:0", "bad"} {
		if _, err := v.whoIs(t.Context(), src); !errors.Is(err, errIdentity) {
			t.Errorf("invalid source accepted: %s", src)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := v.whoIs(ctx, remote); !errors.Is(err, errIdentity) {
		t.Fatal("canceled request accepted")
	}
	client.self.TailscaleIPs = nil
	if _, err := v.whoIs(t.Context(), remote); !errors.Is(err, errIdentity) {
		t.Fatal("scheme C accepted without a self address")
	}
}

func TestLocalRoot(t *testing.T) {
	if localRoot("relative") || !localRoot(t.TempDir()) {
		t.Fatal("incorrect handling of local paths")
	}
	if runtime.GOOS == "windows" {
		for _, path := range []string{`\\example.invalid\share\private`, `\\?\C:\private`, `C:\private:stream`, `C:\`} {
			if localRoot(path) {
				t.Errorf("unsafe Windows path accepted: %q", path)
			}
		}
	}
}

func TestRefuseUnsafeConfig(t *testing.T) {
	if run(t.Context(), nil) == nil {
		t.Fatal("implicit start accepted")
	}
	_, s := fixture()
	if _, err := loadConfig(writeConfig(t, s, "{}")); err == nil {
		t.Fatal("trailing JSON accepted")
	}
	for _, origin := range []string{"http://localhost:8080", "http://192.0.2.1", "http://198.18.1.1", "http://100.64.0.1:0", "http://100.64.0.1:70000", "https://example.invalid"} {
		s.Namespace.ServerURL = origin
		if _, err := loadConfig(writeConfig(t, s, "")); err == nil {
			t.Errorf("accepted %s", origin)
		}
	}
	s.Namespace.Channel = protocol.TransportModeSchemeCPublicDomainHTTPS
	root := writeConfig(t, s, "")
	if _, err := loadConfig(root); err == nil {
		t.Fatal("scheme C accepted without key pair")
	}
	if _, err := existingServer(filepath.Join(root, "tsnet"), "srv"); err == nil {
		t.Fatal("uninitialized state accepted")
	}
}

func syntheticEnrollment(t *testing.T, st ipn.StateStore) ipn.Prefs {
	t.Helper()
	put := func(k ipn.StateKey, data []byte, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if err := st.WriteState(k, data); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := enrolledHost(st, "srv"); err == nil {
		t.Fatal("accepted empty state")
	}
	machine, err := key.NewMachine().MarshalText()
	put(ipn.MachineKeyStateKey, machine, err)
	put(ipn.CurrentProfileStateKey, []byte("profile-test"), nil)
	profiles, err := json.Marshal(map[ipn.ProfileID]ipn.LoginProfile{"test": {ID: "test", Key: "profile-test", NodeID: "srv"}})
	put(ipn.KnownProfilesStateKey, profiles, err)
	p := ipn.Prefs{Hostname: "observer", WantRunning: true, Persist: &persist.Persist{NodeID: "srv", PrivateNodeKey: key.NewNode()}}
	data, err := json.Marshal(p)
	put("profile-test", data, err)
	return p
}

func TestEnrolledState(t *testing.T) {
	st := new(mem.Store)
	p := syntheticEnrollment(t, st)
	put := func(k ipn.StateKey, data []byte, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if err := st.WriteState(k, data); err != nil {
			t.Fatal(err)
		}
	}
	if host, err := enrolledHost(st, "srv"); err != nil || host != p.Hostname {
		t.Fatal("dedicated state rejected")
	}
	if _, err := enrolledHost(st, "other"); err == nil {
		t.Fatal("wrong state accepted")
	}
	put(ipn.ServeConfigKey("test"), []byte(`{"TCP":{"8080":{}}}`), nil)
	if _, err := enrolledHost(st, "srv"); err == nil {
		t.Fatal("node with existing Serve configuration accepted")
	}
	put(ipn.ServeConfigKey("test"), []byte("{}"), nil)
	if _, err := enrolledHost(st, "srv"); err != nil {
		t.Fatal("empty Serve configuration rejected")
	}
	p.LoggedOut = true
	data, err := json.Marshal(p)
	put("profile-test", data, err)
	if _, err := enrolledHost(st, "srv"); err == nil {
		t.Fatal("logged-out state accepted")
	}
}

// No TCP sockets are opened during shutdown testing.
type idleListener struct{ closed chan struct{} }

func (l idleListener) Accept() (net.Conn, error) { <-l.closed; return nil, net.ErrClosed }
func (l idleListener) Addr() net.Addr            { return &net.TCPAddr{} }
func (l idleListener) Close() error              { close(l.closed); return nil }

func TestCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	ln := idleListener{make(chan struct{})}
	if err := serve(ctx, ln, http.NotFoundHandler()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ln.closed:
	default:
		t.Fatal("listener still open")
	}
}
