package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/fullpath"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/types/key"
)

const demoRelay = "100.100.88.24"

func pathFixture() (*ipnstate.Status, *ipnstate.PeerStatus, *ipnstate.PeerStatus) {
	st, p := fixture()
	st.Self.PublicKey = key.NewNode().Public()
	p.PublicKey = key.NewNode().Public()
	p.InNetworkMap = true
	r := &ipnstate.PeerStatus{
		PublicKey: key.NewNode().Public(), ID: "relay-demo", HostName: "relay",
		Online: true, InNetworkMap: true, TailscaleIPs: []netip.Addr{netip.MustParseAddr(demoRelay)},
	}
	st.Peer = map[key.NodePublic]*ipnstate.PeerStatus{p.PublicKey: p, r.PublicKey: r}
	return st, p, r
}

func TestPathCommand(t *testing.T) {
	for _, line := range []string{"paths", "path list", "path " + exampleIP + " off", "path " + exampleIP + " manual " + demoRelay, "path " + exampleIP + " auto " + demoRelay + " 100.100.88.25", "path " + exampleIP + " assist " + demoRelay} {
		a, err := parse(strings.Fields(line))
		if err != nil || a.readonly() != (a.name == "paths") {
			t.Error(line)
		}
	}
	for _, line := range []string{"", "path", "path-window --privileged " + exampleIP + " off", "path 127.0.0.1 off", "path demo auto " + demoRelay, "path " + exampleIP + " manual", "path " + exampleIP + " off " + demoRelay, "path " + exampleIP + " auto " + exampleIP, "path " + exampleIP + " auto https://relay.invalid", "path " + exampleIP + " auto " + demoRelay + " " + demoRelay, "path " + exampleIP + " manual " + demoRelay + " 100.100.88.25", "path " + exampleIP + " auto " + demoRelay + " 100.100.88.25 100.100.88.26 100.100.88.27", "path " + exampleIP + " assist 100.100.88.24:33433"} {
		if _, err := parsePath(strings.Fields(line)); err == nil {
			t.Error(line)
		}
	}
}

func TestPathExplanationOutput(t *testing.T) {
	s := fullpath.Snapshot{Self: "here", Paths: []fullpath.Path{{
		Mode: "auto", Peer: "there", Reason: "cooldown", Updated: time.Now().Unix(),
		Progress: &fullpath.Progress{Wait: 14}, Relays: []fullpath.Candidate{{ID: "site", State: "waiting_peer"}},
	}}}
	v, ok := s.Refs(map[string]string{"there": exampleIP, "site": demoRelay})
	var out bytes.Buffer
	if !ok || showPaths(&out, &transportPanel{Paths: v}, nil) != nil ||
		!strings.Contains(out.String(), "本轮采样时剩余约 14 秒") ||
		strings.Count(out.String(), "本窗口未发出探测") != 2 || strings.Contains(out.String(), "0/0") {
		t.Fatal("incorrect local decision notes")
	}
}

func TestPathTargetChecksAllMappings(t *testing.T) {
	now := time.Now()
	st, p, r := pathFixture()
	_, stamp := pathMap(st, now)
	a, err := parse([]string{"path-window", stamp, exampleIP, "auto", demoRelay})
	if err != nil {
		t.Fatal(err)
	}
	v, err := pathTarget(a, st, now)
	if err != nil || v.Self != string(st.Self.ID) || v.Peer != string(p.ID) || v.Mode != "auto" || len(v.Relays) != 1 || v.Relays[0] != string(r.ID) {
		t.Fatal("not bound to verified member")
	}
	r.Online = false
	if _, err := pathTarget(a, st, now); err == nil {
		t.Error("offline relay")
	}
	r.Online = true
	r.HostName = "changed"
	if _, err := pathTarget(a, st, now); err == nil {
		t.Error("stale selection")
	}
	r.HostName = "relay"
	r.ShareeNode = true
	if _, err := pathTarget(a, st, now); err == nil {
		t.Error("shared relay")
	}
	r.ShareeNode = false
	r.TailscaleIPs = p.TailscaleIPs
	if _, stamp := pathMap(st, now); stamp != "" {
		t.Error("ambiguous selection")
	}
}

func TestPathPanelPrivacyAndWrite(t *testing.T) {
	st, p, r := pathFixture()
	calls := 0
	lc := &local.Client{UseSocketOnly: true, OmitAuth: true, Transport: localOnly{fakeTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Path != "/localapi/v0/observer/path" {
			t.Fatal("wrong API")
		}
		if req.Method == http.MethodPost {
			var c fullpath.Change
			if !fullpath.IsWrite(req) || json.NewDecoder(req.Body).Decode(&c) != nil || c.Peer != string(p.ID) || c.Mode != "manual" || len(c.Relays) != 1 || c.Relays[0] != string(r.ID) {
				t.Fatal("write contract")
			}
		}
		b, err := json.Marshal(fullpath.Snapshot{Self: string(st.Self.ID), Paths: []fullpath.Path{
			{Peer: string(p.ID), Mode: "manual", Reason: "connecting", Updated: time.Now().Unix(), Relays: []fullpath.Candidate{{ID: string(r.ID), State: "connecting"}}},
		}})
		if err != nil {
			return nil, err
		}
		return &http.Response{Request: req, StatusCode: 200, Body: io.NopCloser(bytes.NewReader(b)), Header: make(http.Header)}, nil
	})}}
	a := action{"path", exampleIP + " manual " + demoRelay}
	if applyPath(t.Context(), lc, a, st, st, &ipn.Prefs{ShieldsUp: true}) == nil || calls != 0 {
		t.Fatal("shields")
	}
	if err := applyPath(t.Context(), lc, a, st, st, &ipn.Prefs{}); err != nil {
		t.Fatal(err)
	}
	v := readPaths(t.Context(), lc, st)
	if calls != 2 || v == nil || len(v.Members) != 2 || v.Paths[0].Peer != exampleIP || v.Paths[0].Relays[0].ID != demoRelay {
		t.Fatal("read panel")
	}
	b, err := json.Marshal(v)
	if err != nil || bytes.Contains(b, []byte("-demo")) || bytes.Contains(b, []byte("nodekey")) {
		t.Fatal("exposed identity")
	}
	var out bytes.Buffer
	if showPaths(&out, v, nil) != nil || !strings.Contains(out.String(), "—") || strings.Contains(out.String(), "0.0 ms") {
		t.Fatal("invented quality")
	}
}
