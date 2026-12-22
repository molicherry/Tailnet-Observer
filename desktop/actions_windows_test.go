package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"tailscale.com/ipn"
)

type fakeLocal struct {
	state                   controlState
	prefs                   ipn.Prefs
	mask                    *ipn.MaskedPrefs
	asks, reads, writes     int
	loginCalls, logoutCalls int
	reject, ignore, denied  bool
	err                     error
	atPrompt                func()
}

func (f *fakeLocal) EditPrefs(ctx context.Context, m *ipn.MaskedPrefs) (*ipn.Prefs, error) {
	if ctx.Err() != nil {
		panic("cancelled edit")
	}
	f.writes++
	f.mask = m
	if !f.ignore {
		f.prefs.ApplyEdits(m)
	}
	return &f.prefs, f.err
}

func (f *fakeLocal) Logout(ctx context.Context) error {
	if ctx.Err() != nil {
		panic("cancelled logout")
	}
	f.logoutCalls++
	return f.err
}
func (f *fakeLocal) login(ctx context.Context) error {
	if ctx.Err() != nil {
		panic("cancelled login")
	}
	f.loginCalls++
	return f.err
}

func testDesktop(t *testing.T, state string, prefs ipn.Prefs) (*Desktop, *fakeLocal, string) {
	t.Helper()
	f := &fakeLocal{state: controlState{state: state, node: "private-self", profile: "private-profile",
		prefs: settings(&prefs), exits: []exitChoice{{id: "private-device", label: "sample-exit"}}}, prefs: prefs}
	d := &Desktop{actions: &localActions{
		read: func(ctx context.Context) (controlState, controlAPI, error) {
			f.reads++
			if f.denied {
				return controlState{}, nil, errors.New("non-public details")
			}
			v := f.state
			v.exits = slices.Clone(v.exits)
			v.prefs.advertised = slices.Clone(v.prefs.advertised)
			return v, f, ctx.Err()
		},
		confirm: func(_ context.Context, text string) (bool, error) {
			if text == "" || strings.Contains(text, "private-") {
				t.Error("unsafe native prompt")
			}
			f.asks++
			if f.atPrompt != nil {
				f.atPrompt()
			}
			return !f.reject, nil
		},
		choose: func(_ context.Context, items []exitChoice, action string) (int, error) {
			if action != "exit-choose" && action != "monitor-probe" {
				t.Error("unrecognized picker purpose")
			}
			if len(items) == 0 {
				t.Error("empty selection")
			}
			return 0, nil
		},
	}}
	d.start(t.Context())
	t.Cleanup(func() { d.stop(t.Context()) })
	v := d.preview(t.Context(), Network{State: state})
	if v == nil || v.Revision == "" {
		t.Fatal("no local view")
	}
	encoded, err := json.Marshal(v)
	if err != nil || strings.Contains(string(encoded), "private") || strings.Contains(string(encoded), "sample-exit") {
		t.Fatal("raw values in UI")
	}
	return d, f, v.Revision
}

func TestLocalActionMasksAndReadback(t *testing.T) {
	lan := netip.MustParsePrefix("192.0.2.0/24")
	advert := []netip.Prefix{lan, netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("::/0")}
	for _, tc := range []struct {
		action       string
		before, want ipn.Prefs
		bit          string
	}{
		{"connect", ipn.Prefs{}, ipn.Prefs{WantRunning: true}, "WantRunningSet"},
		{"disconnect", ipn.Prefs{}, ipn.Prefs{}, "WantRunningSet"},
		{"dns-on", ipn.Prefs{}, ipn.Prefs{CorpDNS: true}, "CorpDNSSet"},
		{"dns-off", ipn.Prefs{CorpDNS: true}, ipn.Prefs{}, "CorpDNSSet"},
		{"routes-on", ipn.Prefs{}, ipn.Prefs{RouteAll: true}, "RouteAllSet"},
		{"routes-off", ipn.Prefs{RouteAll: true}, ipn.Prefs{}, "RouteAllSet"},
		{"shields-on", ipn.Prefs{}, ipn.Prefs{ShieldsUp: true}, "ShieldsUpSet"},
		{"shields-off", ipn.Prefs{ShieldsUp: true}, ipn.Prefs{}, "ShieldsUpSet"},
		{"exit-lan-on", ipn.Prefs{ExitNodeID: "other"}, ipn.Prefs{ExitNodeAllowLANAccess: true}, "ExitNodeAllowLANAccessSet"},
		{"exit-lan-off", ipn.Prefs{ExitNodeID: "other", ExitNodeAllowLANAccess: true}, ipn.Prefs{}, "ExitNodeAllowLANAccessSet"},
		{"unattended-on", ipn.Prefs{}, ipn.Prefs{ForceDaemon: true}, "ForceDaemonSet"},
		{"unattended-off", ipn.Prefs{ForceDaemon: true}, ipn.Prefs{}, "ForceDaemonSet"},
		{"advertise-on", ipn.Prefs{AdvertiseRoutes: []netip.Prefix{lan}}, ipn.Prefs{AdvertiseRoutes: advert}, "AdvertiseRoutesSet"},
		{"advertise-off", ipn.Prefs{AdvertiseRoutes: advert}, ipn.Prefs{AdvertiseRoutes: []netip.Prefix{lan}}, "AdvertiseRoutesSet"},
		{"exit-choose", ipn.Prefs{}, ipn.Prefs{ExitNodeID: "private-device"}, ""},
		{"exit-clear", ipn.Prefs{ExitNodeID: "private-device", ExitNodeAllowLANAccess: true}, ipn.Prefs{}, ""},
	} {
		t.Run(tc.action, func(t *testing.T) {
			state := "Running"
			if tc.action == "connect" {
				state = "Stopped"
			} else {
				tc.before.WantRunning = true
			}
			tc.before.Hostname = "unrelated-local-value"
			d, f, revision := testDesktop(t, state, tc.before)
			got := d.Control(tc.action, revision)
			if got != "requested" || f.writes != 1 || f.asks != 1 || f.reads != 2 || f.prefs.Hostname != tc.before.Hostname {
				t.Fatalf("action response %s", got)
			}
			expected := ipn.MaskedPrefs{Prefs: tc.want}
			if tc.bit != "" {
				reflect.ValueOf(&expected).Elem().FieldByName(tc.bit).SetBool(true)
			} else {
				expected.ExitNodeIDSet, expected.ExitNodeIPSet = true, true
				expected.ExitNodeAllowLANAccessSet = tc.action == "exit-clear"
			}
			if !reflect.DeepEqual(*f.mask, expected) {
				t.Fatal("sent unrelated fields")
			}
			if got := d.Control(tc.action, revision); got != "refresh" || f.writes != 1 || f.asks != 1 {
				t.Fatal("replay")
			}
		})
	}
}

func TestActionsRequireFreshLocalConfirmation(t *testing.T) {
	for _, reason := range []string{"cancel", "closed", "expired", "revision", "unknown", "already-on", "stopped", "account", "node", "options", "exit", "denied", "late", "chooser-cancel", "chooser-range", "disabled"} {
		t.Run(reason, func(t *testing.T) {
			d, f, v := testDesktop(t, "Running", ipn.Prefs{WantRunning: true})
			action := "disconnect"
			switch reason {
			case "cancel":
				f.reject = true
			case "closed":
				f.atPrompt = func() { d.stop(t.Context()) }
			case "expired":
				d.last.at = time.Now().Add(-2 * time.Minute)
			case "revision":
				v += "changed"
			case "unknown":
				action = "private-unrecognized"
			case "already-on":
				action = "connect"
			case "stopped":
				f.state.state = "Stopped"
			case "account":
				f.state.profile = "changed"
			case "node":
				f.state.node = "changed"
			case "options":
				f.state.prefs.dns = true
			case "exit":
				action = "exit-choose"
				f.state.exits[0].id = "changed"
			case "denied":
				f.denied = true
			case "late":
				shown := d.last
				f.atPrompt = func() { shown.at = time.Now().Add(-2 * observationLifetime) }
			case "chooser-cancel", "chooser-range":
				action = "exit-choose"
				d.actions.choose = func(context.Context, []exitChoice, string) (int, error) {
					if reason == "chooser-cancel" {
						return -1, nil
					}
					return 20, nil
				}
			case "disabled":
				d.actions = nil
			}
			result := d.Control(action, v)
			if reason == "late" && (result != "refresh" || f.asks != 1 || f.reads != 1) {
				t.Fatal("expiry during confirmation must prevent another read")
			}
			if result == "requested" || result == "browser" || strings.Contains(result, "private") || f.writes+f.logoutCalls+f.loginCalls != 0 {
				t.Fatal("unconfirmed change")
			}
		})
	}
}

func TestControlLocalAccountAndErrors(t *testing.T) {
	for _, state := range []string{"NeedsLogin", "NoState", "expired"} {
		d, f, v := testDesktop(t, state, ipn.Prefs{})
		if d.Control("login", v) != "browser" || f.loginCalls != 1 || f.asks != 1 || f.writes != 0 {
			t.Fatal("login not interactive")
		}
	}
	d, f, v := testDesktop(t, "Stopped", ipn.Prefs{})
	if d.Control("logout", v) != "requested" || f.logoutCalls != 1 || f.asks != 1 || f.writes != 0 {
		t.Fatal("logout")
	}
	for _, action := range []string{"logout", "login", "disconnect", "dns-on"} {
		state := "Running"
		if action == "login" {
			state = "NeedsLogin"
		}
		d, f, v := testDesktop(t, state, ipn.Prefs{WantRunning: true})
		f.err = errors.New("private-transport-error")
		if action == "dns-on" {
			f.err = nil
			f.ignore = true
		}
		if d.Control(action, v) != "unconfirmed" {
			t.Fatal("unverified acknowledgement")
		}
	}
}

func TestDesktopSerializesConcurrentControls(t *testing.T) {
	d, f, v := testDesktop(t, "Running", ipn.Prefs{WantRunning: true})
	entered, release := make(chan struct{}), make(chan struct{})
	f.atPrompt = func() { close(entered); <-release }
	finished := make(chan string, 1)
	go func() { finished <- d.Control("disconnect", v) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("no confirmation")
	}
	for range 20 {
		if d.Control("disconnect", v) != "unavailable" {
			t.Error("concurrent request")
		}
		if _, err := d.Inspect(); err == nil {
			t.Error("overlapping refresh")
		}
	}
	close(release)
	if <-finished != "requested" || f.writes != 1 || f.asks != 1 {
		t.Fatal("duplicate action")
	}
}

func TestControlAvailability(t *testing.T) {
	p := windowsfull.Report{X64Baseline: true, WintunDigest: "match", Signature: "verified_cached"}
	service := windowsfull.ServiceSnapshot{State: "running", Location: "adjacent"}
	if !eligible(p, service) {
		t.Fatal("valid target")
	}
	server := p
	server.X64Baseline, server.ServerX64 = false, true
	if !eligible(server, service) || eligible(server, windowsfull.ServiceSnapshot{State: "running", Location: "separate"}) {
		t.Fatal("Server target must still own the service")
	}
	for _, edit := range []func(*windowsfull.Report){
		func(r *windowsfull.Report) { r.X64Baseline = true },
		func(r *windowsfull.Report) { r.WintunDigest = "mismatch" },
		func(r *windowsfull.Report) { r.Signature = "untrusted" },
	} {
		q := server
		edit(&q)
		if eligible(q, service) {
			t.Fatal("ambiguous platform or untrusted Server driver")
		}
	}
	for _, other := range []windowsfull.ServiceSnapshot{{State: "running", Location: "separate"}, {State: "stopped", Location: "adjacent"}, {State: "running", Location: "unknown"}} {
		if eligible(p, other) {
			t.Fatal("unmanaged service")
		}
	}
	for _, edit := range []func(*windowsfull.Report){func(p *windowsfull.Report) { p.X64Baseline = false }, func(p *windowsfull.Report) { p.WintunDigest = "mismatch" }, func(p *windowsfull.Report) { p.Signature = "not_checked" }} {
		q := p
		edit(&q)
		if eligible(q, service) {
			t.Fatal("unsupported target")
		}
	}
	s := controlState{state: "Running", prefs: preferenceState{want: true}}
	if s.view() != nil {
		t.Fatal("missing account")
	}
	s.node, s.profile = "self", "profile"
	s.prefs.autoExit = true
	s.exits = []exitChoice{{id: "other", label: "example"}}
	v := s.view()
	for _, name := range []string{"exit-clear", "exit-choose", "advertise-on"} {
		if slices.Contains(v.Actions, name) {
			t.Fatal("automatic exit overridden")
		}
	}
	s.prefs.autoExit = false
	s.prefs.advertised = []netip.Prefix{netip.MustParsePrefix("::/0")}
	if slices.Contains(s.view().Actions, "advertise-on") {
		t.Fatal("partial exit routes replaced")
	}
}
