package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/fullpath"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/types/key"
)

type pathFixture struct {
	*fakeLocal
	paths      fullpath.Snapshot
	writesPath int
	changed    bool
}

func (f *pathFixture) readPaths(context.Context, string) (fullpath.Snapshot, error) {
	v := f.paths
	if f.changed {
		v.Paths = []fullpath.Path{{Mode: "assist", Peer: "private-peer", Relays: []fullpath.Candidate{{ID: "private-relay"}}}}
	}
	return v, nil
}
func (f *pathFixture) setPath(_ context.Context, c fullpath.Change) (fullpath.Snapshot, error) {
	f.writesPath++
	if !c.Valid() {
		return fullpath.Snapshot{}, errControl
	}
	f.paths.Paths = nil
	if c.Mode != "off" {
		p := fullpath.Path{Peer: c.Peer, Mode: c.Mode}
		for _, id := range c.Relays {
			p.Relays = append(p.Relays, fullpath.Candidate{ID: id})
		}
		f.paths.Paths = []fullpath.Path{p}
	}
	return f.paths, nil
}

func TestPathChangesAreLocallyConfirmedAndSingleUse(t *testing.T) {
	for _, tc := range []struct{ mode, scenario, want string }{
		{"auto", "", "path-set"}, {"manual", "", "path-set"}, {"assist", "", "path-set"}, {"off", "", "path-native"},
		{"manual", "stale", "refresh"}, {"manual", "cancel", "cancelled"}, {"auto", "new-key", "refresh"},
		{"auto", "other-session", "refresh"}, {"auto", "another-choice", "refresh"}, {"manual", "untrusted", "unavailable"},
		{"manual", "literal", "unavailable"}, {"manual", "duplicate", "unavailable"},
	} {
		t.Run(tc.mode+"-"+tc.scenario, func(t *testing.T) {
			d, local, rev := testDesktop(t, "Running", ipn.Prefs{WantRunning: true})
			f := &pathFixture{fakeLocal: local, paths: fullpath.Snapshot{Self: string(local.state.node), Paths: []fullpath.Path{}}}
			if tc.mode == "off" {
				f.paths.Paths = []fullpath.Path{{Peer: "private-peer", Mode: "auto", Relays: []fullpath.Candidate{{ID: "private-relay"}}}}
			}
			f.state.pathPeers = []pathMember{{id: "private-peer", name: "sample", pub: key.NewNode().Public(), online: true}, {id: "private-relay", name: "trusted", pub: key.NewNode().Public(), online: true}}
			f.state.transport = &f.paths
			d.last.state = f.state
			d.actions.read = func(context.Context) (controlState, controlAPI, error) { return f.state, f, nil }
			v := d.pathPanel(d.last, nil)
			b, err := json.Marshal(v)
			if v == nil || err != nil || strings.Contains(string(b), "private-") || strings.Contains(string(b), "nodekey") {
				t.Fatal("unsafe projection")
			}
			if len(v.Devices) != 2 || v.Devices[0].Key == v.Devices[1].Key {
				t.Fatal("invalid handles")
			}
			act := "path:" + tc.mode + ":" + v.Devices[0].Key
			if tc.mode != "off" {
				act += ":" + v.Devices[1].Key
			}
			switch tc.scenario {
			case "stale":
				rev = "expired"
			case "cancel":
				f.reject = true
			case "new-key":
				f.atPrompt = func() { f.state.pathPeers[0].pub = key.NewNode().Public() }
			case "other-session":
				f.atPrompt = func() { f.state.node = "other" }
			case "another-choice":
				f.atPrompt = func() { f.changed = true }
			case "untrusted":
				act = "path:manual:" + v.Devices[0].Key + ":bad"
			case "literal":
				act = "path:manual:private-peer:private-relay"
			case "duplicate":
				act += ":" + v.Devices[1].Key
			}
			if got := d.Control(act, rev); got != tc.want {
				t.Fatalf("%q, want %q", got, tc.want)
			}
			if d.Control(act, rev) != "refresh" || f.writes != 0 || f.logoutCalls != 0 || f.loginCalls != 0 {
				t.Fatal("replayed or changed unrelated prefs")
			}
			if tc.scenario == "" {
				if f.writesPath != 1 || f.asks != 1 {
					t.Fatal("no single native confirmation")
				}
			} else if f.writesPath != 0 {
				t.Fatal("unverified write")
			}
		})
	}
}
func TestPathMemberAndWriteBoundary(t *testing.T) {
	s := &ipnstate.Status{BackendState: "Running", Self: &ipnstate.PeerStatus{ID: "self"}, Peer: map[key.NodePublic]*ipnstate.PeerStatus{}}
	k := key.NewNode().Public()
	p := &ipnstate.PeerStatus{PublicKey: k, ID: "sample-id", DNSName: "sample.test.invalid.", Online: true, InNetworkMap: true, TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.8")}}
	s.Peer[k] = p
	if v := pathMembers(s, time.Now()); len(v) != 1 || v[0].name != "sample" {
		t.Fatal("missing eligible peer")
	}
	p.ShareeNode = true
	if pathMembers(s, time.Now()) != nil {
		t.Fatal("allowed a shared node")
	}
	tr := localOnly{mockIPC(func(*http.Request) (*http.Response, error) { t.Fatal("raw post"); return nil, nil })}
	r := httptest.NewRequest(http.MethodPost, "http://local-tailscaled.sock/localapi/v0/observer/path", strings.NewReader("{}"))
	r.Header.Set("X-Observer-Path", "1")
	r.Header.Set("Content-Type", "application/json")
	if _, err := tr.RoundTrip(r); err == nil {
		t.Fatal("raw IPC accepted")
	}
}
