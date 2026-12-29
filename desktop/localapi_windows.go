package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/fullpath"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"golang.org/x/sys/windows"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/paths"
	"tailscale.com/safesocket"
	"tailscale.com/tailcfg"
)

var errControl = errors.New("verified local control unavailable")

func eligible(p windowsfull.Report, s windowsfull.ServiceSnapshot) bool {
	return p.SupportsFull() && p.WintunDigest == "match" && p.Signature == "verified_cached" && s.State == "running" && (s.Location == "adjacent" || s.Location == "companion")
}

// Never fall back to the per-user developer pipe. Use the upstream
// identification-only IPC connection so the core enforces user permissions.
func dialInstalled(i windowsfull.Installation) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		path := paths.DefaultTailscaledSocket()
		if network != "tcp" || addr != "local-tailscaled.sock:80" || !paths.IsWindowsProtectedPipe(path) {
			return nil, errControl
		}
		c, err := safesocket.ConnectContext(ctx, path)
		if err != nil {
			return nil, errControl
		}
		fd, ok := c.(interface{ Fd() uintptr })
		if !ok || !i.OwnsPipe(ctx, windows.Handle(fd.Fd())) {
			return nil, errors.Join(errControl, c.Close())
		}
		return c, nil
	}
}

type localOnly struct{ inner http.RoundTripper }

func (a localOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	u := r.URL
	if u == nil || u.Scheme != "http" || u.Host != "local-tailscaled.sock" || u.User != nil ||
		u.Opaque != "" || u.RawPath != "" || u.Fragment != "" || (r.Host != "" && r.Host != u.Host) {
		return nil, errControl
	}
	switch r.Method + " " + u.RequestURI() {
	case "POST /localapi/v0/observer/path":
		if !fullpath.IsWrite(r) {
			return nil, errControl
		}
	case "GET /localapi/v0/observer/path":
	case "POST /localapi/v0/start":
		if r.Context().Value(keyStartContext{}) != true || r.Body == nil || r.Body == http.NoBody {
			return nil, errControl
		}
	case "GET /localapi/v0/status", "GET /localapi/v0/prefs", "GET /localapi/v0/profiles/current", "GET /localapi/v0/observer/full",
		"GET /localapi/v0/watch-ipn-bus?mask=0", "POST /localapi/v0/login-interactive", "POST /localapi/v0/logout", "PATCH /localapi/v0/prefs":
	default:
		return nil, errControl
	}
	res, err := a.inner.RoundTrip(r)
	if err != nil {
		return nil, errControl
	}
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		return nil, errors.Join(errControl, res.Body.Close())
	}
	return res, nil
}

type localCore struct {
	*local.Client
	open func(string) error
}

type profileRef struct {
	ID          ipn.ProfileID
	NodeID      tailcfg.StableNodeID
	LocalUserID ipn.WindowsUserID
	ControlURL  string
}

// Read the current profile only. No need to enumerate other accounts.
func (lc localCore) current(ctx context.Context) (ref profileRef, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://local-tailscaled.sock/localapi/v0/profiles/current", nil)
	if err != nil {
		return ref, errControl
	}
	resp, err := lc.DoLocalRequest(req)
	if err != nil {
		return ref, errControl
	}
	defer func() { err = errors.Join(err, resp.Body.Close()) }()
	if resp.StatusCode != http.StatusOK {
		return ref, errControl
	}
	const limit = 128 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	defer clear(raw)
	if err != nil || len(raw) > limit || len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &ref) != nil {
		return profileRef{}, errControl
	}
	return ref, nil
}

func official(value string) bool { return value == "" || ipn.IsLoginServerSynonym(value) }

func readManaged(ctx context.Context) (controlState, controlAPI, error) {
	var empty controlState
	p, err := windowsfull.Inspect(ctx)
	if err != nil || !p.SupportsFull() || p.WintunDigest != "match" || p.Signature != "verified_cached" {
		return empty, nil, errControl
	}
	instance, ok := windowsfull.LocalInstallation(ctx)
	if !ok {
		return empty, nil, errControl
	}
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return empty, nil, errControl
	}
	tr := localOnly{&http.Transport{DialContext: dialInstalled(instance), DisableKeepAlives: true}}
	lc := localCore{&local.Client{Transport: tr, UseSocketOnly: true, OmitAuth: true}, launchOfficial}
	s, err := lc.snapshot(ctx, u.User.Sid.String(), time.Now())
	if err != nil {
		return empty, nil, errControl
	}
	s.service = instance
	return s, lc, nil
}

func (lc localCore) snapshot(ctx context.Context, sid string, now time.Time) (controlState, error) {
	var s controlState
	ref, err := lc.current(ctx)
	if err != nil || sid == "" || !official(ref.ControlURL) ||
		(ref.LocalUserID != "" && string(ref.LocalUserID) != sid) {
		return s, errControl
	}
	prefs, err := lc.GetPrefs(ctx)
	if err != nil || prefs == nil || !official(prefs.ControlURL) {
		return s, errControl
	}
	st, err := lc.Status(ctx)
	if err != nil || st == nil {
		return s, errControl
	}
	after, err := lc.current(ctx)
	if err != nil || after != ref || ctx.Err() != nil {
		return s, errControl
	}
	n := summarize(st, now)
	if n.State == "unknown" || st.Self != nil && st.Self.ID != "" && st.Self.ID != ref.NodeID {
		return s, errControl
	}
	if ref.ID != "" && string(ref.LocalUserID) != sid {
		return s, errControl
	}
	if (n.State == "Running" || n.State == "Stopped") && !st.HaveNodeKey {
		return s, errControl
	}
	s = controlState{profile: ref.ID, node: ref.NodeID, state: n.State, prefs: settings(prefs), user: ref.LocalUserID}
	s.keyEntry, s.loginPage = keyOpportunity(st, prefs, ref)
	// Use the same machine label as the device list, from the verified
	// active account only. Never substitute a login name, OS user or ID.
	if st.HaveNodeKey && st.Self != nil && st.Self.ID != "" && ref.ID != "" &&
		(n.State == "Running" || n.State == "Stopped" || n.State == "expired") {
		s.localName = localMachineLabel(st.Self)
	}
	if n.State == "Running" && n.Peers != nil {
		if st.Self.UserID != 0 && (st.Self.Tags == nil || st.Self.Tags.Len() == 0) && !st.Self.ShareeNode && st.Self.AltSharerUserID == 0 {
			s.owner = st.Self.UserID
		}
		s.exits = exitOptions(st, now)
		s.peers = nativeOptions(st, now, false)
		s.devices = deviceLines(st, now)
		s.links = statusLinks(st, n, now)
		s.pathPeers = pathMembers(st, now)
		if st.TUN && st.CurrentTailnet != nil {
			s.surveyNetwork = string(st.CurrentTailnet.StableID)
			s.receivers = receiverOptions(st, now)
		}
	}
	return s, nil
}

func receiverOptions(st *ipnstate.Status, now time.Time) []windowsfull.ReceiverOption {
	if st == nil || !st.TUN || st.Self == nil || st.CurrentTailnet == nil || st.BackendState != "Running" {
		return nil
	}
	peers := make([]windowsfull.ReceiverPeer, 0, len(st.Peer))
	for _, p := range st.Peer {
		if p == nil {
			continue
		}
		entry := windowsfull.ReceiverPeer{ID: string(p.ID), DNSName: p.DNSName, HostName: p.HostName, IPs: p.TailscaleIPs,
			Eligible: p.Online && !expired(p, now) && !p.ShareeNode && p.AltSharerUserID == 0}
		if p.Tags != nil {
			entry.Tags = p.Tags.AsSlice()
		}
		peers = append(peers, entry)
	}
	return windowsfull.ReceiverOptions(string(st.CurrentTailnet.StableID), string(st.Self.ID), peers)
}

// Use a single, unambiguous device label in a native Windows menu. Full
// DNS names, IDs and address lists never leave the native process.
var deviceLabel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$`)

func localMachineLabel(self *ipnstate.PeerStatus) string {
	if self == nil || self.ID == "" {
		return ""
	}
	if self.DNSName != "" {
		if _, e := netip.ParseAddr(strings.TrimSuffix(self.DNSName, ".")); e == nil {
			return ""
		}
	}
	name := safeDisplayName(self)
	if strings.EqualFold(name, string(self.ID)) {
		return ""
	}
	return name
}

func exitOptions(st *ipnstate.Status, now time.Time) []exitChoice {
	return nativeOptions(st, now, true)
}

func nativeOptions(st *ipnstate.Status, now time.Time, exits bool) []exitChoice {
	if st == nil || st.Self == nil {
		return nil
	}
	var list []exitChoice
	labels := map[string]int{}
	for _, p := range st.Peer {
		if p == nil || p.ID == "" || p.ID == st.Self.ID || !p.Online || expired(p, now) {
			continue
		}
		if exits && !p.ExitNodeOption {
			continue
		}
		if !exits {
			v4 := 0
			for _, ip := range p.TailscaleIPs {
				if ip.Is4() && protocol.IsTailnetIP(ip) {
					v4++
				}
			}
			if v4 != 1 || !ingest.ValidID(string(p.ID)) {
				continue
			}
		}
		name, _, _ := strings.Cut(p.DNSName, ".")
		if name == "" {
			name = p.HostName
		}
		if !safeShortName(name) {
			continue
		}
		name = strings.ToLower(name)
		labels[name]++
		list = append(list, exitChoice{id: p.ID, label: name})
	}
	list = slices.DeleteFunc(list, func(o exitChoice) bool { return labels[o.label] != 1 })
	slices.SortFunc(list, func(a, b exitChoice) int { return strings.Compare(a.label, b.label) })
	if len(list) > 128 {
		return nil
	}
	return list
}

var officialLogin = regexp.MustCompile(`^https://login\.tailscale\.com/a/[A-Za-z0-9_-]{8,128}$`)

func launchOfficial(link string) error {
	if !officialLogin.MatchString(link) {
		return errControl
	}
	p, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return errControl
	}
	return windows.ShellExecute(0, nil, p, nil, nil, windows.SW_SHOWNORMAL)
}

func (lc localCore) login(ctx context.Context) (err error) {
	watch, err := lc.WatchIPNBus(ctx, 0)
	if err != nil {
		return errControl
	}
	defer func() { err = errors.Join(err, watch.Close()) }()
	if lc.StartLoginInteractive(ctx) != nil {
		return errControl
	}
	for ctx.Err() == nil {
		n, err := watch.Next()
		if err != nil || n.ErrMessage != nil {
			return errControl
		}
		if n.BrowseToURL == nil {
			continue
		}
		if ctx.Err() != nil || !officialLogin.MatchString(*n.BrowseToURL) {
			return errControl
		}
		return lc.open(*n.BrowseToURL)
	}
	return errControl
}
