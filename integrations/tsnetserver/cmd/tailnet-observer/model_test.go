package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/types/key"
)

const exampleIP = "100.100.88.19"

func TestKeyLoginRequiresNewLocalProfile(t *testing.T) {
	st := &ipnstate.Status{Version: version, BackendState: "NeedsLogin", TUN: true}
	p := &ipn.Prefs{}
	state := func(p *ipn.Prefs, want bool) {
		t.Helper()
		v, err := summarize(st, p, time.Now())
		if err != nil || v.KeyLogin != want {
			t.Fatalf("key entry visibility=%v, expected %v (%v)", v.KeyLogin, want, err)
		}
	}
	state(p, true)
	state(nil, false)
	st.HaveNodeKey = true
	state(p, false)
	st.HaveNodeKey = false
	st.BackendState = "NeedsMachineAuth"
	state(p, false)
	for _, cmd := range []string{"login-key", "login-key-window"} {
		if a, err := parse([]string{cmd}); err != nil || a.readonly() {
			t.Fatal("unusable or unprivileged action")
		}
		if _, err := parse([]string{cmd, "not-a-key"}); err == nil {
			t.Fatal("accepted command-line secret")
		}
	}
}

func TestVersionRequiresLiveMatchingService(t *testing.T) {
	s := snapshot{State: "Running", Collector: "active"}
	now := time.Unix(10000, 0)
	for _, invalid := range []string{"Observer 43 9995 24e", "Observer 42 9909 24e", "Observer 42 10001 24e", "Observer 42 9995 raw.invalid", "Observer 42 9995 24e extra", ""} {
		s.receipt("Observer 42 9995 24e", 42, now)
		if s.ServerVersion != "24e" || s.ServerReceipt == "" {
			t.Fatal("missing current version")
		}
		s.receipt(invalid, 42, now)
		if s.ServerVersion != "" || s.ServerReceipt != "" {
			t.Fatal("old or untrusted receipt survived a restart")
		}
	}
	s.Collector = "inactive"
	s.receipt("Observer 42 9995 24e", 42, now)
	if s.ServerVersion != "" {
		t.Fatal("version reported without active collector")
	}
}

func TestDeviceShowsOnlySelectedRelay(t *testing.T) {
	p := &ipnstate.PeerStatus{Active: true, Relay: "home"}
	for _, tc := range []struct {
		path       protocol.PathType
		name, want string
	}{
		{protocol.PathTypeDERP, "lab/2a", "DERP 中继 · lab/2a"},
		{protocol.PathTypePeerRelay, "other-hop", "设备中继 · other-hop"},
		{protocol.PathTypeDERP, "server.invalid", "DERP 中继 · 名称未确认"},
		{protocol.PathTypeDirectIPv4, "old", "IPv4 直连"},
		{protocol.PathTypeUnknown, "old", "路径未确认"},
	} {
		if got := deviceRoute(p, protocol.CorePeer{Selected: tc.path, RelayName: tc.name}); got != tc.want {
			t.Errorf("wrong path: %q", got)
		}
	}
}

func fixture() (*ipnstate.Status, *ipnstate.PeerStatus) {
	self := &ipnstate.PeerStatus{ID: "self-demo", DNSName: "desktop.demo.invalid.", HostName: "desktop", Online: true, TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.100.88.11")}}
	other := &ipnstate.PeerStatus{ID: "other-demo", HostName: "other", Online: true, TailscaleIPs: []netip.Addr{netip.MustParseAddr(exampleIP)}, ExitNodeOption: true}
	return &ipnstate.Status{Version: version, TUN: true, HaveNodeKey: true, BackendState: "Running", Self: self, TailscaleIPs: self.TailscaleIPs, CurrentTailnet: &ipnstate.TailnetStatus{StableID: "test-domain"}, Peer: map[key.NodePublic]*ipnstate.PeerStatus{{}: other}, AuthURL: "private-placeholder"}, other
}

func TestCommandsAndView(t *testing.T) {
	for _, value := range []string{"off", exampleIP, "on", "127.0.0.1", "::1", "fd7a:115c:a1e0::1", "8.8.8.8", "100.100.88.19:80"} {
		if _, e := parse([]string{"probe", value}); (e == nil) != (value == "off" || value == exampleIP) {
			t.Fatal(value, e)
		}
	}
	for _, line := range []string{"", "status", "devices", "snapshot", "login", "logout", "monitor on", "monitor off", "monitor " + exampleIP, "exit-node " + exampleIP, "dns on", "advertise-exit off", "shields on", "exit-lan off", "help", "tray"} {
		if _, e := parse(strings.Fields(line)); e != nil {
			t.Error(line, e)
		}
	}
	for _, line := range []string{"monitor 127.0.0.1", "monitor 10.1.1.1", "monitor https://demo.invalid", "exit-node 100.100.88.01", "exit-node ::1", "dns yes", "login --auth-key", "logout now", "routes on ;", "status -h", "--probe-peer", "help reset", "login-window url", "monitor on --force"} {
		if _, e := parse(strings.Fields(line)); e == nil {
			t.Error(line)
		}
	}
	st, other := fixture()
	v, err := summarize(st, nil, time.Now())
	if err != nil || v.Prefs != nil || v.Self.Name != "desktop" || len(v.Devices) != 1 || !v.Devices[0].Exit {
		t.Fatal("invalid view", err)
	}
	raw, err := json.Marshal(v)
	if err != nil || strings.Contains(string(raw), "private-placeholder") || strings.Contains(string(raw), "self-demo") || strings.Contains(string(raw), "demo.invalid") || strings.Contains(string(raw), string(other.ID)) {
		t.Fatal("overexposed local status")
	}
	other.HostName = "untrusted\nline"
	other.Expired = true
	if d := peer(other, time.Now()); d.State != "expired" || d.Name != "—" || d.Exit {
		t.Fatal("invalid peer")
	}
	st.Version = "1.106.4"
	if _, err := summarize(st, nil, time.Now()); err == nil {
		t.Fatal("accepted stock service")
	}
}

func TestMasksPreserveOtherControlChoices(t *testing.T) {
	st, other := fixture()
	before := ipn.Prefs{WantRunning: true, CorpDNS: true, RunSSH: true, OperatorUser: "operator", AdvertiseRoutes: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}}
	for _, a := range []action{{"connect", ""}, {"disconnect", ""}, {"dns", "off"}, {"routes", "on"}, {"shields", "on"}, {"advertise-exit", "on"}, {"exit-node", exampleIP}, {"exit-node", "off"}} {
		original := before.Clone()
		mask, err := a.mask(st, &before, time.Now())
		if err != nil || !before.Equals(original) {
			t.Fatal(a, err)
		}
		after := before.Clone()
		after.ApplyEdits(mask)
		if !after.RunSSH || after.OperatorUser != before.OperatorUser || !after.AdvertiseRoutes[0].IsValid() ||
			a.name != "dns" && !after.CorpDNS || a.name != "disconnect" && !after.WantRunning {
			t.Fatal("unrelated change", a)
		}
		if a.name == "advertise-exit" && (!after.AdvertisesExitNode() || len(after.AdvertiseRoutes) != 3) {
			t.Fatal("subnet lost")
		}
		if a.name == "exit-node" && a.value == exampleIP && after.ExitNodeID != other.ID {
			t.Fatal("wrong peer")
		}
	}
	other.Online = false
	if _, err := (action{"exit-node", exampleIP}).mask(st, &before, time.Now()); err == nil {
		t.Fatal("offline peer")
	}
	if _, err := (action{"exit-lan", "on"}).mask(st, &before, time.Now()); err == nil {
		t.Fatal("no exit")
	}
	if _, err := selected(st, "100.100.88.11", false, time.Now()); err == nil {
		t.Fatal("self")
	}
	if _, err := selected(st, exampleIP, false, time.Now()); err == nil {
		t.Fatal("offline receiver")
	}
	before.ControlURL = "https://demo.invalid"
	if _, err := (action{"dns", "off"}).mask(st, &before, time.Now()); err == nil {
		t.Fatal("unapproved control server")
	}
}

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPrivateAPIAndRedirection(t *testing.T) {
	hits := 0
	inner := fakeTransport(func(r *http.Request) (*http.Response, error) {
		hits++
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{"https://demo.invalid"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	for _, url := range []string{"http://local-tailscaled.sock/localapi/v0/status", "http://demo.invalid/localapi/v0/status", "http://local-tailscaled.sock/localapi/v0/logout", "http://local-tailscaled.sock/localapi/v0/status?x=1"} {
		r, e := http.NewRequestWithContext(t.Context(), "GET", url, nil)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = (localOnly{inner}).RoundTrip(r); !errors.Is(e, errCore) {
			t.Fatal("unexpected local call")
		}
	}
	if hits != 1 {
		t.Fatal(hits)
	}
	if !officialURL.MatchString("https://login.tailscale.com/a/synthetic-fixture") || officialURL.MatchString("https://login.tailscale.com/a/synthetic-fixture?code=demo") || officialURL.MatchString("http://login.tailscale.com/a/synthetic-fixture") {
		t.Fatal("official page scope")
	}
}

func TestCLIRevalidatesBeforeChange(t *testing.T) {
	st, _ := fixture()
	for _, change := range []string{"ok", "different-node", "different-prefs", "rejected"} {
		p := &ipn.Prefs{WantRunning: true}
		calls := 0
		lc := localClient(nil)
		lc.Transport = localOnly{fakeTransport(func(req *http.Request) (*http.Response, error) {
			calls++
			var data any
			switch req.Method + " " + req.URL.Path {
			case "GET /localapi/v0/status":
				next, _ := fixture()
				if change == "different-node" {
					next.Self.ID = "changed"
				}
				data = next
			case "GET /localapi/v0/prefs":
				next := p.Clone()
				next.CorpDNS = change == "different-prefs"
				data = next
			case "PATCH /localapi/v0/prefs":
				// Sync and AutoUpdate normalize unset optionals on JSON round-trip.
				// Require the exact wire payload AND the decoded mask seen by the daemon.
				want := ipn.MaskedPrefs{Prefs: ipn.Prefs{CorpDNS: true}, CorpDNSSet: true}
				wantWire, err := json.Marshal(&want)
				if err != nil {
					t.Fatal(err)
				}
				body, err := io.ReadAll(req.Body)
				var mask, decoded ipn.MaskedPrefs
				if err != nil || !bytes.Equal(bytes.TrimSpace(body), wantWire) || json.Unmarshal(body, &mask) != nil || json.Unmarshal(wantWire, &decoded) != nil || !reflect.DeepEqual(mask, decoded) {
					t.Fatal("unexpected preferences sent")
				}
				next := p.Clone()
				if change != "rejected" {
					next.ApplyEdits(&mask)
				}
				data = next
			default:
				t.Fatal("unexpected request", req.Method, req.URL.Path)
			}
			raw, err := json.Marshal(data)
			if err != nil {
				t.Fatal(err)
			}
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
		})}
		err := apply(t.Context(), lc, action{"dns", "on"}, st, p, nil)
		if (err == nil) != (change == "ok") || strings.HasPrefix(change, "different") && calls != 2 {
			t.Fatal(change, calls, err)
		}
	}
}
