package androidfull

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"go4.org/netipx"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/net/dns"
	"tailscale.com/net/tsaddr"
	"tailscale.com/tailcfg"
	"tailscale.com/tsd"
	"tailscale.com/wgengine"
	"tailscale.com/wgengine/router"
)

// Engine callbacks may run with wgengine locks held. Only copy immutable
// configuration here. Android's worker establishes the VPN after validation.
type platformNetwork struct {
	mu      sync.Mutex
	pending configuration
	live    atomic.Pointer[configuration]
	enabled atomic.Bool
}
type configuration struct {
	route *router.Config
	dns   dns.OSConfig
}

var baseDNS atomic.Pointer[[]netip.Addr]

func validBaseDNS(ip netip.Addr) bool {
	return ip.IsGlobalUnicast() && !ip.Is4In6() && ip.Zone() == "" &&
		ip != tsaddr.TailscaleServiceIP() && ip != tsaddr.TailscaleServiceIPv6()
}
func (n *platformNetwork) Up() error { return nil }
func (n *platformNetwork) Set(r *router.Config) error {
	n.mu.Lock()
	n.pending.route = r.Clone()
	n.mu.Unlock()
	return nil
}
func (n *platformNetwork) SetDNS(d dns.OSConfig) error {
	n.mu.Lock()
	n.pending.dns = d
	n.mu.Unlock()
	return nil
}
func (n *platformNetwork) flush() error {
	n.mu.Lock()
	cfg := n.pending
	n.live.Store(&cfg)
	n.mu.Unlock()
	return nil
}
func (n *platformNetwork) Close() error {
	n.mu.Lock()
	n.live.Store(nil)
	n.pending = configuration{}
	n.mu.Unlock()
	return nil
}
func (*platformNetwork) SupportsSplitDNS() bool { return false }
func (*platformNetwork) GetBaseConfig() (dns.OSConfig, error) {
	ips := baseDNS.Load()
	if ips == nil || len(*ips) == 0 {
		return dns.OSConfig{}, dns.ErrGetBaseConfigNoResolvers
	}
	return dns.OSConfig{Nameservers: slices.Clone(*ips)}, nil
}

func (d *Device) ObserverPlatform(cfg *wgengine.Config, sys *tsd.System) {
	sys.Set(&d.shares)
	cfg.Router, cfg.DNS, cfg.ReconfigureVPN = &d.platform, &d.platform, d.platform.flush
	d.platform.enabled.Store(true)
}
func (*Device) ObserverInitialPrefs(p *ipn.Prefs) {
	p.CorpDNS, p.RouteAll = false, false
	// Fail closed for inbound connections until the profile's local settings
	// have been checked. A mismatched profile never inherits the old exit.
	p.ShieldsUp = true
}

type peerOptions struct {
	DNSName, HostName                               string
	TailscaleIPs                                    []netip.Addr
	Tags                                            []string
	Online                                          bool
	KeyExpiry                                       time.Time
	ID                                              string
	UserID                                          uint64
	ExitNodeOption, ExitNode, InNetworkMap, Expired bool
	PrimaryRoutes                                   []netip.Prefix
	TaildropTarget                                  ipnstate.TaildropTargetStatus
	PublicKey                                       string
	ShareeNode                                      bool
	AltSharerUserID                                 uint64
}
type networkSettings struct {
	DNS, Subnets, Shield, LAN bool
	Exit                      string
}
type Network struct {
	DNS, Subnets, Shield, LAN  bool
	Exit, ExitName             string
	Exits                      []Choice
	AppliedDNS, AppliedSubnets int
}
type Choice struct{ Key, Name string }

func (s status) each(f func(protocol.PeerLinkSample, peerOptions)) {
	for _, p := range s.node.Peers {
		opt, ok := s.options[p.PeerNodeID]
		if ok && opt.InNetworkMap && !opt.Expired && !p.Presence.KeyExpired && p.PeerNodeID != s.Self && ingest.ValidID(p.PeerNodeID) {
			f(p, opt)
		}
	}
}
func eligible(p protocol.PeerLinkSample) bool {
	return p.Presence.Online != nil && *p.Presence.Online && !p.Presence.KeyExpired
}
func label(p protocol.PeerLinkSample) string {
	if p.Presence.MachineName != "" {
		return p.Presence.MachineName
	}
	if len(p.PeerTailnetIPs) != 0 {
		return p.PeerTailnetIPs[0]
	}
	return "未命名设备"
}
func (c *Client) networkView(s status) Network {
	v := c.prefs
	view := Network{DNS: v.DNS, Subnets: v.Subnets, Shield: v.Shield, LAN: v.LAN}
	if v.Exit != "" {
		view.Exit = c.ref("exit", v.Exit)
		view.ExitName = "已选节点不可用"
	}
	s.each(func(p protocol.PeerLinkSample, opt peerOptions) {
		if !opt.ExitNodeOption || !eligible(p) {
			return
		}
		if opt.ID == v.Exit {
			view.ExitName = label(p)
		}
		view.Exits = append(view.Exits, Choice{c.ref("exit", opt.ID), label(p)})
	})
	return view
}

type preferenceEngine interface {
	apply(context.Context, networkSettings) error
	loadSettings(string) ([]byte, error)
}

func (*core) loadSettings(path string) ([]byte, error) { return privateFile(path) }

func (p networkSettings) matches(v *ipn.Prefs) bool {
	return v != nil && p.Shield == v.ShieldsUp && p.Subnets == v.RouteAll && p.DNS == v.CorpDNS && p.LAN == v.ExitNodeAllowLANAccess &&
		string(v.ExitNodeID) == p.Exit && !v.ExitNodeIP.IsValid() && v.AutoExitNode == ""
}
func (p networkSettings) mask() *ipn.MaskedPrefs {
	return &ipn.MaskedPrefs{Prefs: ipn.Prefs{CorpDNS: p.DNS, RouteAll: p.Subnets, ShieldsUp: p.Shield, ExitNodeID: tailcfg.StableNodeID(p.Exit), ExitNodeAllowLANAccess: p.LAN},
		CorpDNSSet: true, RouteAllSet: true, ShieldsUpSet: true, ExitNodeIDSet: true, ExitNodeIPSet: true, AutoExitNodeSet: true, ExitNodeAllowLANAccessSet: true}
}
func (c *core) apply(ctx context.Context, n networkSettings) error {
	current, err := c.client.GetPrefs(ctx)
	if err != nil {
		return errUnavailable
	}
	if n.matches(current) {
		return nil
	}
	v, err := c.client.EditPrefs(ctx, n.mask())
	if err != nil || !n.matches(v) {
		return errUnavailable
	}
	return nil
}

func (c *Client) prefPath() string {
	return filepath.Join(c.root, "network-"+(target{Origin: c.session}).key()+".json")
}
func (c *Client) restoreNetwork(ctx context.Context) error {
	engine, ok := c.engine.(preferenceEngine)
	if !ok {
		return nil
	}
	var n networkSettings
	b, err := engine.loadSettings(c.prefPath())
	if err == nil {
		if json.Unmarshal(b, &n) != nil || (n.Exit != "" && !ingest.ValidID(n.Exit)) || n.Exit == "" && n.LAN {
			return errUnavailable
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return errUnavailable
	}
	if err = engine.apply(ctx, n); err != nil {
		return err
	}
	c.prefs = n
	return nil
}

// Settings edits accept exactly one named action and a fresh session handle.
// A caller cannot inject routes, resolvers, an IP or an arbitrary exit ID.
func (c *Client) editNetwork(ctx context.Context, s status, a action) error {
	e, ok := c.engine.(preferenceEngine)
	if !ok || !c.device.platform.enabled.Load() {
		return errUnavailable
	}
	n := c.prefs
	switch a.Kind {
	case "dns":
		n.DNS = a.Enabled
	case "subnets":
		n.Subnets = a.Enabled
	case "shield":
		n.Shield = a.Enabled
	case "lan":
		if n.Exit == "" {
			return errUnavailable
		}
		n.LAN = a.Enabled
	case "exit":
		n.Exit = ""
		n.LAN = false
		if a.Key != "" {
			s.each(func(p protocol.PeerLinkSample, o peerOptions) {
				if eligible(p) && o.ExitNodeOption && c.ref("exit", o.ID) == a.Key {
					n.Exit = o.ID
				}
			})
			if n.Exit == "" {
				return errUnavailable
			}
		}
	default:
		return errUnavailable
	}
	if n == c.prefs {
		return nil
	}
	data, err := json.Marshal(n)
	if err != nil {
		return errUnavailable
	}
	if err = e.apply(ctx, n); err == nil {
		next, verify := c.engine.status(ctx)
		if verify == nil && next.identity == s.identity && next.state == "ready" && ctx.Err() == nil {
			if err = atomicFile(c.prefPath(), data); err == nil {
				c.prefs = n
				if n.Shield {
					c.device.shares.stop()
				}
				return nil
			}
		} else {
			err = errUnavailable
		}
	}
	rollback, cancel := context.WithTimeout(c.ctx, 4*time.Second)
	defer cancel()
	live, statusErr := c.engine.status(rollback)
	if statusErr != nil || live.identity != s.identity || e.apply(rollback, c.prefs) != nil {
		return errors.Join(errUnavailable, c.reset())
	}
	return err
}

func (c *Client) networkPlan(s status) (Plan, error) {
	plan, err := routing(s.node)
	if err != nil {
		return Plan{}, err
	}
	if !c.device.platform.enabled.Load() {
		return plan, nil
	}
	return plan.withConfig(s, c.prefs, c.device.platform.live.Load())
}

func (p Plan) withConfig(s status, n networkSettings, cfg *configuration) (Plan, error) {
	if cfg == nil || cfg.route == nil {
		return Plan{}, errUnavailable
	}
	r := cfg.route
	for _, ip := range p.Local {
		if !slices.ContainsFunc(r.LocalAddrs, func(a netip.Prefix) bool { return a.IsSingleIP() && a.Addr().String() == ip }) {
			return Plan{}, errUnavailable
		}
	}
	if len(r.Routes) > 4096 || len(r.LocalRoutes) > 1024 {
		return Plan{}, errUnavailable
	}
	var installed, extra netipx.IPSetBuilder
	for _, prefix := range r.Routes {
		installed.AddPrefix(prefix)
	}
	ready, err := installed.IPSet()
	if err != nil {
		return Plan{}, errUnavailable
	}
	if n.Exit != "" {
		// The engine supplies both defaults, including its own blackholes if
		// the chosen exit is temporarily unreachable. Never synthesize one.
		for _, prefix := range []netip.Prefix{tsaddr.AllIPv4(), tsaddr.AllIPv6()} {
			if !ready.ContainsPrefix(prefix) {
				return Plan{}, errUnavailable
			}
			extra.AddPrefix(prefix)
		}
		p.Exit = true
	} else if n.Subnets {
		s.each(func(_ protocol.PeerLinkSample, o peerOptions) {
			for _, prefix := range o.PrimaryRoutes {
				if prefix.IsValid() && prefix.Bits() > 0 && prefix == prefix.Masked() && !prefix.Addr().Is4In6() &&
					!prefix.Addr().IsLoopback() && !prefix.Addr().IsMulticast() && ready.ContainsPrefix(prefix) {
					extra.AddPrefix(prefix)
				}
			}
		})
	}
	for _, except := range r.LocalRoutes {
		if !except.IsValid() || except.Bits() == 0 {
			return Plan{}, errUnavailable
		}
		extra.RemovePrefix(except)
	}
	if n.Subnets && !p.Exit {
		subnets, err := extra.IPSet()
		if err != nil {
			return Plan{}, errUnavailable
		}
		p.subnets = len(subnets.Prefixes())
	}
	if n.DNS {
		if len(cfg.dns.Nameservers) > 16 || len(cfg.dns.SearchDomains) > 64 {
			return Plan{}, errUnavailable
		}
		for _, ip := range cfg.dns.Nameservers {
			if !ip.IsGlobalUnicast() || ip.Is4In6() || ip.Zone() != "" {
				return Plan{}, errUnavailable
			}
			if ip == tsaddr.TailscaleServiceIP() || ip == tsaddr.TailscaleServiceIPv6() {
				if !ready.Contains(ip) {
					return Plan{}, errUnavailable
				}
				extra.Add(ip)
			}
			p.DNS = append(p.DNS, ip.String())
		}
		for _, d := range cfg.dns.SearchDomains {
			domain := strings.TrimSuffix(string(d), ".")
			if domain != "" {
				p.Domains = append(p.Domains, domain)
			}
		}
	}
	set, err := extra.IPSet()
	if err != nil {
		return Plan{}, errUnavailable
	}
	for _, prefix := range set.Prefixes() {
		p.Networks = append(p.Networks, prefix.String())
	}
	if len(p.Networks) > 1024 {
		return Plan{}, errUnavailable
	}
	return p, nil
}
