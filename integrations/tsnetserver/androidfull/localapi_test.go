//go:build integration

package androidfull

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"tailscale.com/client/local"
	"tailscale.com/drive"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnauth"
	"tailscale.com/ipn/ipnlocal"
	"tailscale.com/ipn/lapitest"
	"tailscale.com/ipn/localapi"
	"tailscale.com/net/memnet"
	"tailscale.com/tailcfg"
	"tailscale.com/tailcfg/nodecap"
	"tailscale.com/tsd"
	"tailscale.com/types/key"
	"tailscale.com/types/logger"
	"tailscale.com/types/netmap"
	"tailscale.com/types/persist"
	"tailscale.com/util/set"
)

// Keep the saved target identical to lapitest.NewUnreachableControlClient.
// The backend checks preferences before it invokes the test client factory.
const isolatedControl = "https://127.0.0.1:1"

// Exercise tsnet's real LocalAPI and preference manager with no system
// daemon, user credentials, control login or real TUN. The receiver of
// LocalAPI requests is an in-memory pipe, as in the Android build.
func isolatedLocalAPI(t *testing.T, dev *Device) (*core, *ipnlocal.LocalBackend) {
	t.Helper()
	t.Setenv("TS_PANIC_IF_HIT_MAIN_CONTROL", "true")
	sys := tsd.NewSystem()
	sys.Set(&dev.shares)
	b := lapitest.NewBackend(t, lapitest.WithSys(sys))
	h := localapi.NewHandler(localapi.HandlerConfig{
		Actor: ipnauth.Self, Backend: b, Logf: logger.Discard, EventBus: sys.Bus.Get(),
	})
	h.PermitRead, h.PermitWrite = true, true
	ln := memnet.Listen("local-tailscaled.sock:80")
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Error(err)
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})
	return &core{client: &local.Client{Dial: ln.Dial, OmitAuth: true}}, b
}

func syntheticMap(t *testing.T, b *ipnlocal.LocalBackend, allowDrive bool) {
	t.Helper()
	self := &tailcfg.Node{
		ID: 1, User: 20, StableID: "test-phone", Key: key.NewNode().Public(),
		Hostinfo:  (&tailcfg.Hostinfo{Hostname: "phone"}).View(),
		Addresses: []netip.Prefix{netip.MustParsePrefix("100.64.0.4/32")},
	}
	peer := &tailcfg.Node{
		ID: 2, User: 20, StableID: "test-exit", Key: key.NewNode().Public(),
		// The backend reads the exit's advertised services during DNS selection.
		Hostinfo:   (&tailcfg.Hostinfo{Hostname: "gateway"}).View(),
		Addresses:  []netip.Prefix{netip.MustParsePrefix("100.64.0.1/32")},
		AllowedIPs: []netip.Prefix{netip.MustParsePrefix("100.64.0.1/32"), netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("::/0")},
	}
	caps := make(set.Set[nodecap.Cap])
	if allowDrive {
		caps.Add(nodecap.TaildriveShare)
	}
	b.ForTest().SetNetMap(&netmap.NetworkMap{SelfNode: self.View(), Peers: []tailcfg.NodeView{peer.View()}, AllCaps: caps})
}

func TestAndroidLocalAPIShareRegistration(t *testing.T) {
	d := NewDevice()
	c, b := isolatedLocalAPI(t, d)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	marker := t.TempDir()
	s := &drive.Share{Name: "lab", Path: marker}
	syntheticMap(t, b, false)
	if _, err := c.drive().DriveShareList(ctx); err == nil {
		t.Fatal("absent drive capability accepted")
	}
	if err := c.drive().DriveShareSet(ctx, s); err == nil {
		t.Fatal("published without policy")
	}
	syntheticMap(t, b, true)
	if err := c.drive().DriveShareSet(ctx, s); err != nil {
		t.Fatalf("register private marker: %v", err)
	}
	list, err := c.drive().DriveShareList(ctx)
	if err != nil || len(list) != 1 || list[0].As != "" || list[0].Path != marker || list[0].Name != "lab" {
		t.Fatal("marker or actor mismatch", err)
	}
	tree := &temporaryTree{root: t.TempDir()}
	if err := os.WriteFile(filepath.Join(tree.root, "item.txt"), []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	fs := treeFS{tree, "lab", "example", time.Now().UnixMilli(), false}
	if err := d.shares.publish(ctx, fs, marker, func(context.Context) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if code, data := serveTree(&d.shares, drive.PermissionReadOnly, "GET", "/lab/item.txt", ""); code != 200 || data != "synthetic" {
		t.Fatal("read failed", code)
	}
	if err := c.drive().DriveShareRemove(ctx, "lab"); err != nil {
		t.Fatal(err)
	}
	if code, _ := serveTree(&d.shares, drive.PermissionReadWrite, "GET", "/lab/item.txt", ""); code != 403 || d.shares.snapshot() != nil {
		t.Fatal("unregistered share still active")
	}
	if files, err := os.ReadDir(marker); err != nil || len(files) != 0 {
		t.Fatal("stored files in marker directory")
	}
}

func TestAndroidLocalAPIProfileAndNetwork(t *testing.T) {
	c, b := isolatedLocalAPI(t, NewDevice())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	p := ipn.NewPrefs()
	p.ControlURL = isolatedControl
	p.Hostname = "test-phone"
	p.WantRunning = false
	b.ForTest().SetPrefs(p)
	if err := b.ForTest().SetPersist(&persist.Persist{NodeID: "test-phone", UserProfile: tailcfg.UserProfile{ID: 20, LoginName: "phone@example.invalid", DisplayName: "Test phone"}}); err != nil {
		t.Fatal(err)
	}
	syntheticMap(t, b, false)
	items, err := c.listProfiles(ctx)
	if err != nil || len(items) != 1 || !items[0].current || items[0].node != "test-phone" {
		t.Fatal("failed to verify profile through LocalAPI", err, len(items))
	}
	for i, settings := range []networkSettings{
		{}, {DNS: true}, {DNS: true, Subnets: true, Shield: true},
		{Exit: "test-exit"}, {Exit: "test-exit", LAN: true}, {},
	} {
		if err := c.apply(ctx, settings); err != nil {
			t.Fatalf("apply preference %d: %v", i, err)
		}
		got, err := c.client.GetPrefs(ctx)
		if err != nil || !settings.matches(got) || got.WantRunning || got.Hostname != "test-phone" || got.ControlURL != isolatedControl {
			t.Fatalf("unexpected LocalAPI preference after step %d", i)
		}
	}
}

func TestAndroidLocalAPISwitch(t *testing.T) {
	c, b := isolatedLocalAPI(t, NewDevice())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	// Persist two synthetic profiles using the test backend. Its control
	// client is pinned by lapitest to an unreachable loopback target.
	for i, name := range []string{"first", "second"} {
		if i != 0 {
			if err := c.client.SwitchToEmptyProfile(ctx); err != nil {
				t.Fatal("create profile", err)
			}
		}
		p := ipn.NewPrefs()
		p.ControlURL = isolatedControl
		p.Hostname = "test-" + name
		p.WantRunning = false
		p.CorpDNS = i == 1
		p.ShieldsUp = i == 0
		b.ForTest().SetPrefs(p)
		if err := b.ForTest().SetPersist(&persist.Persist{NodeID: tailcfg.StableNodeID("test-" + name), UserProfile: tailcfg.UserProfile{ID: tailcfg.UserID(20 + i), LoginName: name + "@example.invalid", DisplayName: name}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"first", "second"} {
		items, err := c.listProfiles(ctx)
		if err != nil || len(items) != 2 {
			t.Fatalf("profiles=%d, err=%v", len(items), err)
		}
		var id string
		for _, item := range items {
			if !item.current && item.node == "test-"+name {
				id = item.id
			}
		}
		if id == "" {
			t.Fatal("no saved alternative")
		}
		if err := c.switchTo(ctx, id); err != nil {
			t.Fatal("switch", err)
		}
		owner, _, err := c.client.ProfileStatus(ctx)
		if err != nil || string(owner.ID) != id || string(owner.NodeID) != "test-"+name {
			t.Fatal("unexpected profile", err)
		}
		p, err := c.client.GetPrefs(ctx)
		if err != nil || p.Hostname != "test-"+name || p.CorpDNS != (name == "second") || p.ShieldsUp != (name == "first") || !p.WantRunning || p.ControlURL != isolatedControl {
			t.Fatal("profile preferences crossed identities", err)
		}
	}
}
