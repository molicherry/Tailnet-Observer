// Command tailnet-observer is the local Linux Full client. It does not run
// inside a collector, delegate VPN control to a server or accept shell text.
package main

import (
	"errors"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
)

const version = "1.106.4-observer-full"

var (
	errInput    = errors.New("请核对操作和参数。用 tailnet-observer help 查看可用命令")
	errCore     = errors.New("无法确认 Observer Full 服务、当前身份或权限，本次操作未获确认")
	errAuth     = errors.New("需要本机管理员权限。请从独立控制台用 sudo 执行这条命令")
	errJoin     = errors.New("请核对接收端地址、已有采集配置和服务状态。未确认新的上报")
	officialURL = regexp.MustCompile(`^https://login\.tailscale\.com/a/[A-Za-z0-9_-]{8,128}$`)
	label       = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}$`)
)

type device struct {
	Name, IP, State string
	Exit, Selected  bool
	Passive         *localReading `json:"Passive,omitempty"`
}
type settings struct {
	DNS, Routes, Shields, ExitLAN, AdvertiseExit bool
	HasExit                                      bool
}
type snapshot struct {
	State     string
	Self      device
	Devices   []device
	Prefs     *settings
	Collector string
	Probe     string
}

func tailIP(s string) (netip.Addr, bool) {
	a, e := netip.ParseAddr(s)
	return a, e == nil && a.String() == s && a.Zone() == "" && !a.Is4In6() && protocol.IsTailnetIP(a)
}

func peer(p *ipnstate.PeerStatus, now time.Time) device {
	if p == nil {
		return device{State: "unknown"}
	}
	name, _, _ := strings.Cut(p.DNSName, ".")
	if !label.MatchString(name) {
		name = p.HostName
	}
	if !label.MatchString(name) {
		name = "—"
	}
	d := device{Name: name, State: "offline", Selected: p.ExitNode}
	switch {
	case p.Expired || p.KeyExpiry != nil && !p.KeyExpiry.After(now):
		d.State = "expired"
	case p.Online:
		d.State = "online"
	}
	for _, a := range p.TailscaleIPs {
		if _, ok := tailIP(a.String()); ok && (d.IP == "" || a.Is4()) {
			d.IP = a.String()
		}
	}
	d.Exit = p.ExitNodeOption && d.State == "online" && d.IP != ""
	return d
}

func summarize(st *ipnstate.Status, p *ipn.Prefs, now time.Time) (snapshot, error) {
	return summarizeWithLinks(st, p, now, nil)
}

func summarizeWithLinks(st *ipnstate.Status, p *ipn.Prefs, now time.Time, quality map[string]*localReading) (snapshot, error) {
	if st == nil || st.Version != version || !st.TUN {
		return snapshot{}, errCore
	}
	switch st.BackendState {
	case "NoState", "Starting", "NeedsLogin", "NeedsMachineAuth", "Running", "Stopped", "InUseOtherUser":
	default:
		return snapshot{}, errCore
	}
	v := snapshot{State: st.BackendState, Devices: []device{}, Collector: "unknown"}
	if st.Self != nil {
		v.Self = peer(st.Self, now)
	}
	if st.BackendState == "Running" {
		if st.Self == nil || !st.HaveNodeKey || !ingest.ValidID(string(st.Self.ID)) || st.CurrentTailnet == nil || !ingest.ValidID(string(st.CurrentTailnet.StableID)) {
			return snapshot{}, errCore
		}
		for _, other := range st.Peer {
			if other == nil || other.ID == st.Self.ID || !ingest.ValidID(string(other.ID)) {
				continue
			}
			d := peer(other, now)
			if d.State != "expired" && !other.ShareeNode && other.AltSharerUserID == 0 {
				d.Passive = quality[string(other.ID)]
			}
			v.Devices = append(v.Devices, d)
		}
		slices.SortFunc(v.Devices, func(a, b device) int {
			if a.Name != b.Name {
				return strings.Compare(a.Name, b.Name)
			}
			return strings.Compare(a.IP, b.IP)
		})
	}
	if p != nil {
		if p.ControlURL != "" && !ipn.IsLoginServerSynonym(p.ControlURL) {
			return snapshot{}, errCore
		}
		v.Prefs = &settings{DNS: p.CorpDNS, Routes: p.RouteAll, Shields: p.ShieldsUp, ExitLAN: p.ExitNodeAllowLANAccess,
			AdvertiseExit: p.AdvertisesExitNode(), HasExit: p.ExitNodeID != "" || p.ExitNodeIP.IsValid() || p.AutoExitNode != ""}
	}
	return v, nil
}

func selected(st *ipnstate.Status, address string, exit bool, now time.Time) (tailcfg.StableNodeID, error) {
	ip, ok := tailIP(address)
	if !ok || st == nil || st.Self == nil || st.BackendState != "Running" || slices.Contains(st.Self.TailscaleIPs, ip) {
		return "", errInput
	}
	var id tailcfg.StableNodeID
	for _, p := range st.Peer {
		if p == nil || !slices.Contains(p.TailscaleIPs, ip) {
			continue
		}
		if id != "" || p.ID == st.Self.ID || !ingest.ValidID(string(p.ID)) || peer(p, now).State != "online" || exit && !p.ExitNodeOption {
			return "", errInput
		}
		id = p.ID
	}
	if id == "" {
		return "", errInput
	}
	return id, nil
}

type action struct{ name, value string }

func parse(args []string) (action, error) {
	if len(args) == 0 {
		return action{name: "status"}, nil
	}
	a := action{name: args[0]}
	switch a.name {
	case "-h", "--help", "help":
		a.name = "help"
	case "status", "snapshot", "desktop", "tray", "login", "login-window", "connect", "disconnect", "logout", "devices":
	case "dns", "routes", "shields", "exit-lan", "advertise-exit":
		if len(args) != 2 || args[1] != "on" && args[1] != "off" {
			return action{}, errInput
		}
		a.value = args[1]
		return a, nil
	case "exit-node", "monitor", "probe":
		if len(args) != 2 {
			return action{}, errInput
		}
		a.value = args[1]
		if a.value == "off" || a.name == "monitor" && a.value == "on" {
			return a, nil
		}
		if ip, ok := tailIP(a.value); !ok || a.name == "probe" && !ip.Is4() {
			return action{}, errInput
		}
		return a, nil
	default:
		return action{}, errInput
	}
	if len(args) != 1 {
		return action{}, errInput
	}
	return a, nil
}

func (a action) readonly() bool {
	switch a.name {
	case "status", "snapshot", "devices":
		return true
	}
	return false
}

// Construct a narrow mask for one explicit local decision. Never replace
// unrelated DNS, SSH, subnets, operator, account or control-plane settings.
func (a action) mask(st *ipnstate.Status, p *ipn.Prefs, now time.Time) (*ipn.MaskedPrefs, error) {
	if p == nil || st == nil || !st.HaveNodeKey || st.Self == nil || !ingest.ValidID(string(st.Self.ID)) ||
		(st.BackendState != "Running" && st.BackendState != "Stopped") || p.LoggedOut || p.ControlURL != "" && !ipn.IsLoginServerSynonym(p.ControlURL) {
		return nil, errCore
	}
	m := new(ipn.MaskedPrefs)
	on := a.value == "on"
	switch a.name {
	case "connect", "disconnect":
		m.WantRunningSet = true
		m.WantRunning = a.name == "connect"
	case "dns":
		m.CorpDNSSet = true
		m.CorpDNS = on
	case "routes":
		m.RouteAllSet = true
		m.RouteAll = on
	case "shields":
		m.ShieldsUpSet = true
		m.ShieldsUp = on
	case "exit-lan":
		if on && (p.ExitNodeID == "" && !p.ExitNodeIP.IsValid() || p.AutoExitNode != "") {
			return nil, errInput
		}
		m.ExitNodeAllowLANAccessSet = true
		m.ExitNodeAllowLANAccess = on
	case "advertise-exit":
		if on && (p.ExitNodeID != "" || p.ExitNodeIP.IsValid() || p.AutoExitNode != "") {
			return nil, errInput
		}
		m.AdvertiseRoutesSet = true
		m.AdvertiseRoutes = slices.Clone(p.AdvertiseRoutes)
		m.SetAdvertiseExitNode(on)
		if m.AdvertisesExitNode() != on {
			return nil, errInput
		}
	case "exit-node":
		if p.AutoExitNode != "" {
			return nil, errInput
		}
		m.ExitNodeIDSet, m.ExitNodeIPSet = true, true
		if a.value == "off" {
			m.ExitNodeAllowLANAccessSet = true
			break
		}
		if p.AdvertisesExitNode() {
			return nil, errInput
		}
		id, err := selected(st, a.value, true, now)
		if err != nil {
			return nil, err
		}
		m.ExitNodeID = id
	default:
		return nil, errInput
	}
	return m, nil
}
