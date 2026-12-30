package main

import (
	"context"
	"crypto/rand"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/fullpath"
	wc "github.com/molicherry/Tailnet-Observer/internal/wincollector"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"tailscale.com/ipn"
	"tailscale.com/tailcfg"
)

// The view only describes locally available actions and configured options.
// An option being enabled is not evidence that the VPN or a route works.
type ControlView struct {
	Revision    string   `json:"revision"`
	Actions     []string `json:"actions"`
	DNS         bool     `json:"dns"`
	Routes      bool     `json:"routes"`
	Unattended  bool     `json:"unattended"`
	Shields     bool     `json:"shields"`
	ExitLAN     bool     `json:"exitLAN"`
	UsingExit   bool     `json:"usingExit"`
	Advertising bool     `json:"advertising"`
	Sharing     int      `json:"sharing,omitempty"`
}

type exitChoice struct {
	id    tailcfg.StableNodeID
	label string
}

type preferenceState struct {
	want, loggedOut, dns, routes, unattended bool
	exitID                                   tailcfg.StableNodeID
	exitIP                                   netip.Addr
	autoExit, allowLAN, shields              bool
	advertised                               []netip.Prefix
}

func settings(p *ipn.Prefs) preferenceState {
	return preferenceState{want: p.WantRunning, loggedOut: p.LoggedOut, dns: p.CorpDNS, routes: p.RouteAll, unattended: p.ForceDaemon,
		exitID: p.ExitNodeID, exitIP: p.ExitNodeIP, autoExit: p.AutoExitNode != "", allowLAN: p.ExitNodeAllowLANAccess,
		advertised: slices.Clone(p.AdvertiseRoutes), shields: p.ShieldsUp}
}

type controlState struct {
	surveyNetwork string                       // native only, from the verified system tunnel
	receivers     []windowsfull.ReceiverOption // native only, never a WebView selection
	pathPeers     []pathMember
	transport     *fullpath.Snapshot
	service       windowsfull.Installation
	profile       ipn.ProfileID
	node          tailcfg.StableNodeID
	keyEntry      bool
	loginPage     [32]byte // only to reject a stale local gesture
	localName     string   // display only, never an identity or authorization check
	state         string
	prefs         preferenceState
	exits         []exitChoice
	peers         []exitChoice // native menus only
	devices       []deviceLine
	user          ipn.WindowsUserID
	owner         tailcfg.UserID
	links         *linkSample
	sharing       int
}

type observation struct {
	background   wc.View
	survey       map[string]pathMember
	packet       map[string]pathMember
	path         *pathSelection
	startup      startupChoice
	monitor      *monitorChild
	canStart     bool
	canConfigure bool
	canCompare   bool
	canRenew     bool
	canProbe     bool
	canPair      bool
	canPassive   bool
	revision     string
	at           time.Time
	state        controlState
}

// Prompts are implemented by native Windows code. Never accept prompt text,
// a URL, a node identifier or arbitrary preferences from a WebView.
type localActions struct {
	survey  surveyWorker
	packet  packetWorker
	tools   *localTools
	read    func(context.Context) (controlState, controlAPI, error)
	confirm func(context.Context, string) (bool, error)
	key     func(context.Context) ([]byte, bool, error)
	choose  func(context.Context, []exitChoice, string) (int, error)
}

type controlAPI interface {
	EditPrefs(context.Context, *ipn.MaskedPrefs) (*ipn.Prefs, error)
	Logout(context.Context) error
	login(context.Context) error
}

func (p preferenceState) same(o preferenceState) bool {
	return p.want == o.want && p.loggedOut == o.loggedOut && p.dns == o.dns && p.routes == o.routes &&
		p.unattended == o.unattended && p.exitID == o.exitID && p.exitIP == o.exitIP &&
		p.autoExit == o.autoExit && p.allowLAN == o.allowLAN && p.shields == o.shields && slices.Equal(p.advertised, o.advertised)
}

func (s controlState) same(o controlState) bool {
	return s.service == o.service && s.owner == o.owner && s.user == o.user && s.profile == o.profile && s.node == o.node && s.state == o.state &&
		s.prefs.same(o.prefs) && slices.Equal(s.exits, o.exits) && s.keyEntry == o.keyEntry && s.loginPage == o.loginPage
}

func (s controlState) view() *ControlView {
	p := s.prefs
	v := &ControlView{DNS: p.dns, Routes: p.routes, Unattended: p.unattended, Shields: p.shields, ExitLAN: p.allowLAN,
		UsingExit:   p.exitID != "" || p.exitIP.IsValid() || p.autoExit,
		Advertising: (&ipn.Prefs{AdvertiseRoutes: p.advertised}).AdvertisesExitNode()}
	switch s.state {
	case "NeedsLogin", "NoState":
		v.Actions = []string{"login"}
		if s.state == "NeedsLogin" && s.keyEntry && s.node == "" && s.profile == "" {
			v.Actions = append(v.Actions, "login-key")
		}
		return v
	case "expired":
		v.Actions = []string{"login"}
		if s.profile != "" && s.node != "" {
			v.Actions = append(v.Actions, "logout")
		}
		return v
	}
	if s.profile == "" || s.node == "" || p.loggedOut {
		return nil
	}
	switch {
	case s.state == "Running" && p.want:
		v.Actions = []string{"disconnect"}
	case s.state == "Stopped" && !p.want:
		v.Actions = []string{"connect"}
	case (s.state == "Starting" || s.state == "NeedsMachineAuth") && p.want:
		v.Actions = []string{"disconnect", "logout"}
		return v
	default:
		return nil
	}
	v.Actions = append(v.Actions, "logout", onOff("dns", p.dns), onOff("routes", p.routes), onOff("shields", p.shields), onOff("unattended", p.unattended))
	if s.user != "" && safeProfileID(s.profile) {
		v.Actions = append(v.Actions, "account-switch")
		if s.state == "Running" {
			v.Actions = append(v.Actions, "drive-list", "drive-share", "drive-unshare", "drive-start")
			if s.sharing > 0 {
				v.Sharing = s.sharing
				v.Actions = append(v.Actions, "drive-stop")
			}
			if s.owner != 0 {
				v.Actions = append(v.Actions, "file-send", "file-receive")
			}
		}
	}
	if s.state == "Running" && len(s.devices) > 0 {
		v.Actions = append(v.Actions, "devices")
	}
	if !p.autoExit {
		if v.UsingExit {
			v.Actions = append(v.Actions, "exit-clear", onOff("exit-lan", p.allowLAN))
		}
		if s.state == "Running" && !v.Advertising && len(s.exits) > 0 {
			v.Actions = append(v.Actions, "exit-choose")
		}
	}
	if !v.UsingExit && s.state == "Running" {
		defaults := 0
		for _, route := range p.advertised {
			if !route.IsValid() || route.Masked() != route {
				return v
			}
			if route.Bits() == 0 {
				defaults++
			}
		}
		if defaults == 0 || defaults == 2 && v.Advertising {
			v.Actions = append(v.Actions, onOff("advertise", v.Advertising))
		}
	}
	return v
}

func onOff(name string, current bool) string {
	if current {
		return name + "-off"
	}
	return name + "-on"
}

func (s controlState) mask(action string, exit exitChoice) *ipn.MaskedPrefs {
	m := new(ipn.MaskedPrefs)
	switch action {
	case "connect", "disconnect":
		m.WantRunningSet, m.WantRunning = true, action == "connect"
	case "dns-on", "dns-off":
		m.CorpDNSSet, m.CorpDNS = true, action == "dns-on"
	case "routes-on", "routes-off":
		m.RouteAllSet, m.RouteAll = true, action == "routes-on"
	case "shields-on", "shields-off":
		m.ShieldsUpSet, m.ShieldsUp = true, action == "shields-on"
	case "exit-lan-on", "exit-lan-off":
		m.ExitNodeAllowLANAccessSet, m.ExitNodeAllowLANAccess = true, action == "exit-lan-on"
	case "unattended-on", "unattended-off":
		m.ForceDaemonSet, m.ForceDaemon = true, action == "unattended-on"
	case "exit-choose", "exit-clear":
		m.ExitNodeIDSet, m.ExitNodeIPSet = true, true
		if action == "exit-choose" {
			if exit.id == "" || !slices.Contains(s.exits, exit) {
				return nil
			}
			m.ExitNodeID = exit.id
		} else {
			m.ExitNodeAllowLANAccessSet = true
		}
	case "advertise-on", "advertise-off":
		m.AdvertiseRoutesSet = true
		m.AdvertiseRoutes = slices.Clone(s.prefs.advertised)
		m.SetAdvertiseExitNode(action == "advertise-on")
		if m.AdvertisesExitNode() != (action == "advertise-on") {
			return nil
		}
	default:
		return nil
	}
	return m
}

const observationLifetime = 60 * time.Second

func (d *Desktop) preview(ctx context.Context, network Network) *ControlView {
	if d.actions == nil {
		return nil
	}
	s, api, err := d.actions.read(ctx)
	if err != nil || s.state != network.State || ctx.Err() != nil {
		return nil
	}
	if session := d.sharing.Load(); session != nil {
		if !session.belongs(s) {
			if !d.stopSharing() {
				return nil
			}
		} else {
			s.sharing = session.count()
		}
	}
	v := s.view()
	if v != nil {
		if s.links != nil {
			if lc, ok := api.(localCore); ok && !lc.completeLinks(ctx, &s) {
				return nil
			}
		}
		v.Revision = rand.Text()
		d.last = &observation{revision: v.Revision, at: time.Now(), state: s}
	}
	return v
}

// Control consumes a single view. The revision is a stale-view check, not
// authority to control the service: the native prompt and SCM/IPC checks
// are mandatory even when a caller knows the current revision.
func (d *Desktop) Control(action, revision string) string {
	if action == "packet-cancel" || action == "survey-cancel" {
		return d.cancelMeasurement(strings.TrimSuffix(action, "-cancel"), revision)
	}
	// A directory is a page. Stale clients must never open an old modal
	// or consume a live control revision while trying to navigate to it.
	if action == "devices" {
		return "unavailable"
	}
	timeout := 2 * time.Minute
	if action == "file-send" || action == "file-receive" {
		timeout = 15 * time.Minute
	}
	ctx, finish, err := d.begin(timeout)
	if err != nil {
		return "unavailable"
	}
	defer finish()
	d.hideDirectory()
	selection := d.last
	d.last = nil
	if strings.HasPrefix(action, "update-") {
		return d.updateAction(ctx, action, revision)
	}
	if d.actions == nil || selection == nil || selection.revision != revision || revision == "" || time.Since(selection.at) > observationLifetime {
		return "refresh"
	}
	if strings.HasPrefix(action, "background-") {
		return d.backgroundControl(ctx, selection, action)
	}
	if (action == "monitor-start" || action == "monitor-configure" || action == "monitor-startup-on") && !desktopAllowed(wc.Inspect()) {
		return "background-busy"
	}
	if d.startup != nil {
		switch action {
		case "monitor-start", "monitor-stop", "monitor-configure", "monitor-startup-on", "monitor-startup-off",
			"login", "login-key", "logout", "account-switch", "disconnect":
			d.startup.manual.Store(true)
			if action == "monitor-configure" || action == "monitor-start" || action == "account-switch" || action == "logout" {
				d.startup.readAt = time.Time{}
			}
		}
	}
	if action == "monitor-start" || action == "monitor-stop" || action == "monitor-configure" || action == "monitor-compare" ||
		action == "monitor-startup-on" || action == "monitor-startup-off" ||
		action == "monitor-probe" || action == "monitor-pair" || action == "monitor-passive" {
		return d.controlMonitor(ctx, selection, action)
	}
	if strings.HasPrefix(action, "survey:") {
		return d.controlSurvey(ctx, selection, action)
	}
	if strings.HasPrefix(action, "packet:") {
		return d.controlPacket(ctx, selection, action)
	}
	if strings.HasPrefix(action, "path:") {
		return d.controlPath(ctx, selection, action)
	}
	v := selection.state.view()
	if v == nil || !slices.Contains(v.Actions, action) {
		return "unavailable"
	}
	switch action {
	case "login-key":
		return d.enrollKey(ctx, selection)
	case "account-switch", "file-send", "file-receive", "drive-list", "drive-share", "drive-unshare", "drive-start", "drive-stop":
		return d.runTool(ctx, selection, action)
	}
	var exit exitChoice
	if action == "exit-choose" {
		if d.actions.choose == nil {
			return "unavailable"
		}
		idx, err := d.actions.choose(ctx, selection.state.exits, action)
		if err != nil {
			return "unavailable"
		}
		if idx < 0 || idx >= len(selection.state.exits) {
			return "cancelled"
		}
		exit = selection.state.exits[idx]
	}
	message := prompt(action, exit.label)
	if message == "" || ctx.Err() != nil {
		return "unavailable"
	}
	yes, err := d.actions.confirm(ctx, message)
	if err != nil {
		return "unavailable"
	}
	if !yes {
		return "cancelled"
	}
	if ctx.Err() != nil || time.Since(selection.at) > observationLifetime {
		return "refresh"
	}
	check, cancel := context.WithTimeout(ctx, 8*time.Second)
	state, api, err := d.actions.read(check)
	cancel()
	if err != nil || api == nil || !state.same(selection.state) || ctx.Err() != nil || time.Since(selection.at) > observationLifetime {
		return "refresh"
	}
	if (action == "logout" || action == "disconnect") && d.sharing.Load() != nil {
		if !d.stopSharing() {
			return "drive-unknown"
		}
		check, cancel := context.WithTimeout(ctx, 8*time.Second)
		fresh, current, readErr := d.actions.read(check)
		cancel()
		if readErr != nil || current == nil || !fresh.same(state) || ctx.Err() != nil || time.Since(selection.at) > observationLifetime {
			return "refresh"
		}
		api = current
	}
	write, stop := context.WithTimeout(ctx, 20*time.Second)
	defer stop()
	if action == "logout" || action == "login" || action == "disconnect" {
		d.previous = nil
		d.trail = linkHistory{}
	}
	switch action {
	case "login":
		if err := api.login(write); err != nil {
			return "unconfirmed"
		}
		return "browser"
	case "logout":
		if err := api.Logout(write); err != nil {
			return "unconfirmed"
		}
	default:
		m := state.mask(action, exit)
		if m == nil {
			return "unavailable"
		}
		after, err := api.EditPrefs(write, m)
		if err != nil || after == nil || !state.acknowledged(m, after) {
			return "unconfirmed"
		}
	}
	return "requested"
}

func (s controlState) acknowledged(m *ipn.MaskedPrefs, after *ipn.Prefs) bool {
	p := s.prefs
	if m.WantRunningSet {
		p.want = m.WantRunning
	}
	if m.CorpDNSSet {
		p.dns = m.CorpDNS
	}
	if m.RouteAllSet {
		p.routes = m.RouteAll
	}
	if m.ShieldsUpSet {
		p.shields = m.ShieldsUp
	}
	if m.ForceDaemonSet {
		p.unattended = m.ForceDaemon
	}
	if m.ExitNodeIDSet {
		p.exitID = m.ExitNodeID
	}
	if m.ExitNodeIPSet {
		p.exitIP = m.ExitNodeIP
	}
	if m.ExitNodeAllowLANAccessSet {
		p.allowLAN = m.ExitNodeAllowLANAccess
	}
	if m.AdvertiseRoutesSet {
		p.advertised = m.AdvertiseRoutes
	}
	return p.same(settings(after))
}

func (d *Desktop) begin(timeout time.Duration) (context.Context, func(), error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ctx == nil || d.ctx.Err() != nil || d.busy {
		return nil, nil, errors.New("local check unavailable")
	}
	ctx, cancel := context.WithTimeout(d.ctx, timeout)
	d.busy = true
	d.serial++
	return ctx, func() {
		cancel()
		d.mu.Lock()
		d.busy = false
		d.mu.Unlock()
	}, nil
}
