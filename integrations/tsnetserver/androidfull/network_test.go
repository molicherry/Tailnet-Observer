package androidfull

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"slices"
	"sync"
	"testing"

	"tailscale.com/ipn"
	"tailscale.com/net/dns"
	"tailscale.com/net/tsaddr"
	"tailscale.com/tsd"
	"tailscale.com/util/dnsname"
	"tailscale.com/wgengine"
	"tailscale.com/wgengine/router"
)

func testConfiguration() *configuration {
	return &configuration{route: &router.Config{LocalAddrs: []netip.Prefix{netip.MustParsePrefix("100.64.0.4/32"), netip.MustParsePrefix("fd7a:115c:a1e0::4/128")},
		Routes: []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.2.0/24")}},
		dns: dns.OSConfig{Nameservers: []netip.Addr{tsaddr.TailscaleServiceIP()}, SearchDomains: []dnsname.FQDN{"lab.invalid."}}}
}
func optionStatus(t *testing.T) status {
	t.Helper()
	s := fakeStatus(t)
	s.options["srv"] = peerOptions{ID: "srv", UserID: 37, InNetworkMap: true, ExitNodeOption: true, PrimaryRoutes: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/25"), netip.MustParsePrefix("198.51.100.0/24"), tsaddr.AllIPv6()}}
	s.options["offline"] = peerOptions{ID: "offline", InNetworkMap: true, ExitNodeOption: true}
	return s
}
func TestPlatformNetworkPlan(t *testing.T) {
	s := optionStatus(t)
	base, err := routing(s.node)
	if err != nil {
		t.Fatal(err)
	}
	cfg := testConfiguration()
	if p, err := base.withConfig(s, networkSettings{}, cfg); err != nil || !p.same(base) {
		t.Fatal("unsolicited network change")
	}
	if p, err := base.withConfig(s, networkSettings{DNS: true}, cfg); err != nil || p.subnets != 0 || len(p.Networks) != 1 {
		t.Fatal("resolver route counted as subnet")
	}
	n := networkSettings{DNS: true, Subnets: true}
	p, err := base.withConfig(s, n, cfg)
	if p.subnets != 1 {
		t.Fatal("expected one subnet and one separate resolver")
	}
	if err != nil || !slices.Equal(p.Networks, []string{"100.100.100.100/32", "192.0.2.0/25"}) || !slices.Equal(p.DNS, []string{"100.100.100.100"}) || !slices.Equal(p.Domains, []string{"lab.invalid"}) || p.same(base) {
		t.Fatalf("incorrect DNS or subnet plan %+v %v", p, err)
	}
	n.Exit = "srv"
	if _, err := base.withConfig(s, n, cfg); err == nil {
		t.Fatal("exit without defaults")
	}
	cfg.route.Routes = append(cfg.route.Routes, tsaddr.AllIPv4(), tsaddr.AllIPv6())
	p, err = base.withConfig(s, n, cfg)
	if err != nil || !p.Exit || p.subnets != 0 || !slices.Equal(p.Networks, []string{"0.0.0.0/0", "::/0"}) {
		t.Fatal("missing blackhole", err)
	}
	cfg.route.LocalRoutes = []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}
	p, err = base.withConfig(s, n, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range p.Networks {
		if netip.MustParsePrefix(v).Contains(netip.MustParseAddr("192.0.2.2")) {
			t.Fatal("ignored router exclusion")
		}
	}
	cfg.route.LocalAddrs = nil
	if _, err := base.withConfig(s, n, cfg); err == nil {
		t.Fatal("stale local route")
	}
	cfg = testConfiguration()
	cfg.dns.Nameservers = []netip.Addr{netip.MustParseAddr("127.0.0.1")}
	if _, err := base.withConfig(s, networkSettings{DNS: true}, cfg); err == nil {
		t.Fatal("loopback DNS")
	}
}
func TestPlatformCallbacksConcurrent(t *testing.T) {
	d := NewDevice()
	var cfg wgengine.Config
	d.ObserverPlatform(&cfg, new(tsd.System))
	initial := ipn.NewPrefs()
	d.ObserverInitialPrefs(initial)
	if initial.RouteAll || initial.CorpDNS || !initial.ShieldsUp {
		t.Fatal("unsafe bootstrap")
	}
	if cfg.DNS.SupportsSplitDNS() {
		t.Fatal("claimed unsupported split DNS")
	}
	if err := cfg.Router.Up(); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.DNS.GetBaseConfig(); err == nil {
		t.Fatal("invented resolvers")
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Go(func() {
			for n := 0; n < 24; n++ {
				conf := testConfiguration()
				if cfg.Router.Set(conf.route) != nil || cfg.DNS.SetDNS(conf.dns) != nil || cfg.ReconfigureVPN() != nil {
					t.Error("platform callbacks")
					return
				}
				conf.route.Routes[0] = netip.Prefix{}
				if got := d.platform.live.Load(); got == nil || got.route == nil || !got.route.Routes[0].IsValid() {
					t.Error("configuration alias")
					return
				}
			}
		})
	}
	wg.Wait()
	if cfg.DNS.Close() != nil || cfg.Router.Close() != nil || d.platform.live.Load() != nil {
		t.Fatal("close")
	}
}

type preferenceFake struct {
	*fakeCore
	applied networkSettings
	fail    bool
}

// Exercise persistence on Windows too. Its synthetic FileMode does not
// represent Android's private mode bits. Android uses privateFile instead.
func (*preferenceFake) loadSettings(path string) ([]byte, error) { return os.ReadFile(path) }
func (f *preferenceFake) apply(ctx context.Context, n networkSettings) error {
	if ctx.Err() != nil || f.fail {
		f.fail = false
		return errUnavailable
	}
	f.applied = n
	return nil
}
func perform(c *Client, a action) error {
	raw, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return c.Control(string(raw))
}
func TestProfileScopedSettingsAndRollback(t *testing.T) {
	f := &preferenceFake{fakeCore: &fakeCore{s: optionStatus(t), f: sampleFrame()}}
	d := NewDevice()
	d.platform.enabled.Store(true)
	d.platform.live.Store(testConfiguration())
	c := &Client{ctx: t.Context(), engine: f, root: t.TempDir(), device: d, online: true}
	v := c.Refresh()
	if v.Session == "" || len(v.Network.Exits) != 1 {
		t.Fatal("eligible exit list", v.State)
	}
	if perform(c, action{Session: v.Session, Kind: "exit", Key: "srv"}) == nil ||
		perform(c, action{Session: v.Session, Kind: "exit", Key: c.ref("exit", "offline")}) == nil ||
		perform(c, action{Session: v.Session, Kind: "lan", Enabled: true}) == nil {
		t.Fatal("accepted forged, offline exit or invalid LAN")
	}
	f.fail = true
	if perform(c, action{Session: v.Session, Kind: "dns", Enabled: true}) == nil || f.applied.DNS || c.prefs.DNS {
		t.Fatal("rollback")
	}
	for _, kind := range []string{"shield", "dns", "subnets", "exit", "lan"} {
		if err := perform(c, action{Session: v.Session, Kind: kind, Enabled: true, Key: v.Network.Exits[0].Key}); err != nil {
			t.Fatal(kind, err)
		}
	}
	if !c.prefs.matches(&c.prefs.mask().Prefs) || c.prefs.Exit != "srv" || !c.prefs.LAN || !c.prefs.Shield {
		t.Fatal("incomplete mask")
	}
	if err := c.reset(); err != nil {
		t.Fatal(err)
	}
	now := c.Refresh()
	if !now.Network.Shield || now.Network.ExitName != "receiver" || now.Session == v.Session {
		t.Fatal("restore", now.State)
	}
	if perform(c, action{Session: v.Session, Kind: "shield"}) == nil {
		t.Fatal("stale setting")
	}
	f.s.Owner++
	if perform(c, action{Session: now.Session, Kind: "shield"}) == nil {
		t.Fatal("different account")
	}
	now = c.Refresh()
	if now.Network.Exit != "" || now.Network.DNS || now.Network.Subnets || now.Network.Shield || now.Network.LAN {
		t.Fatal("profile leak")
	}
}
