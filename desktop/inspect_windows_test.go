package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"tailscale.com/ipn/ipnstate"
	"tailscale.com/types/key"
)

func TestAggregateOnly(t *testing.T) {
	now := time.Now()
	past := now.Add(-time.Minute)
	st := &ipnstate.Status{BackendState: "Running", HaveNodeKey: true, AuthURL: "no-export", Self: &ipnstate.PeerStatus{ID: "self"}, Peer: map[key.NodePublic]*ipnstate.PeerStatus{
		key.NewNode().Public(): {ID: "active", Active: true, DNSName: "no-export", HostName: "no-export"},
		key.NewNode().Public(): {ID: "expired", Active: true, Online: true, KeyExpiry: &past},
		key.NewNode().Public(): {ID: "idle", Online: true},
	}}
	n := summarize(st, now)
	if n.State != "Running" || n.Peers == nil || *n.Peers != 3 || *n.Active != 1 || *n.Expired != 1 ||
		n.Online == nil || *n.Online != 1 || n.Offline == nil || *n.Offline != 1 {
		t.Fatal("layer counts")
	}
	b, err := json.Marshal(n)
	if err != nil || strings.Contains(string(b), "no-export") || strings.Contains(string(b), "idle") {
		t.Fatal("raw status escaped")
	}
	st.Peer[key.NewNode().Public()] = &ipnstate.PeerStatus{ID: "active"}
	if summarize(st, now).Peers != nil {
		t.Fatal("duplicate node counted")
	}
	st.Peer = nil
	if summarize(st, now).Peers != nil {
		t.Fatal("missing peer set treated as empty")
	}
	st.Self.Expired = true
	if n := summarize(st, now); n.State != "expired" || n.Active != nil {
		t.Fatal("expired self")
	}
	st.BackendState = "no-export"
	if n := summarize(st, now); n.State != "unknown" || n.Active != nil {
		t.Fatal("invalid daemon state")
	}
}

func TestOnlyCompleteNetworkEvidenceHasCounts(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	later := now.Add(time.Nanosecond)
	peer := key.NewNode().Public()
	status := func() *ipnstate.Status {
		return &ipnstate.Status{
			BackendState: "Running", HaveNodeKey: true,
			Self: &ipnstate.PeerStatus{ID: "local"},
			Peer: map[key.NodePublic]*ipnstate.PeerStatus{
				peer: {ID: "remote", Active: true},
			},
		}
	}
	// A known empty peer map is distinct from an absent or partial map.
	assert := func(st *ipnstate.Status, state string, counts string) {
		t.Helper()
		n := summarize(st, now)
		b, err := json.Marshal([]*int{n.Peers, n.Active, n.Expired, n.Online, n.Offline})
		if err != nil || n.State != state || string(b) != counts {
			t.Fatalf("want state %s with counts %s", state, counts)
		}
	}
	const unknown = "[null,null,null,null,null]"
	assert(nil, "unknown", unknown)
	for _, state := range []string{"NeedsLogin", "NeedsMachineAuth", "Starting", "NoState", "Stopped"} {
		st := status()
		st.BackendState = state
		assert(st, state, unknown)
	}
	for _, breakIdentity := range []func(*ipnstate.Status){
		func(st *ipnstate.Status) { st.Self = nil },
		func(st *ipnstate.Status) { st.Self.ID = "" },
		func(st *ipnstate.Status) { st.HaveNodeKey = false },
	} {
		st := status()
		breakIdentity(st)
		assert(st, "unknown", unknown)
	}
	for _, p := range []*ipnstate.PeerStatus{nil, {}, {ID: "local"}, {ID: "remote"}} {
		st := status()
		st.Peer[key.NewNode().Public()] = p
		assert(st, "Running", unknown)
	}
	st := status()
	st.Peer[peer].KeyExpiry = &later
	assert(st, "Running", "[1,1,0,0,1]")
	st.Peer[peer].Online = true
	assert(st, "Running", "[1,1,0,1,0]")
	st.Peer[peer].Expired = true
	assert(st, "Running", "[1,0,1,0,0]")
	st.Peer[peer].Expired = false
	st.Peer[peer].KeyExpiry = &now
	assert(st, "Running", "[1,0,1,0,0]")
	delete(st.Peer, peer)
	assert(st, "Running", "[0,0,0,0,0]")
	st.Peer = nil
	assert(st, "Running", unknown)
	st.Self.KeyExpiry = &now
	assert(st, "expired", unknown)
}

func TestShutdown(t *testing.T) {
	d := new(Desktop)
	if _, err := d.Inspect(); err == nil {
		t.Fatal("inspection before startup")
	}
	d.start(t.Context())
	d.stop(t.Context())
	if _, err := d.Inspect(); err == nil {
		t.Fatal("inspection after stop")
	}
}

func TestActivePathsArePointObservations(t *testing.T) {
	now := time.Now()
	expired := now.Add(-time.Minute)
	st := &ipnstate.Status{BackendState: "Running", HaveNodeKey: true, Self: &ipnstate.PeerStatus{ID: "self"}, Peer: map[key.NodePublic]*ipnstate.PeerStatus{
		key.NewNode().Public(): {ID: "private4", CurAddr: "192.0.2.7:321", Relay: "hidden-region", Active: true},
		key.NewNode().Public(): {ID: "private6", CurAddr: "[2001:db8::4]:42", Active: true},
		key.NewNode().Public(): {ID: "private-relay", PeerRelay: "192.0.2.11:35:vni:10", Active: true},
		key.NewNode().Public(): {ID: "private-ambiguous", CurAddr: "192.0.2.10:321", PeerRelay: "192.0.2.8:80:vni:17", Active: true},
		key.NewNode().Public(): {ID: "private-derp", Relay: "hidden-region", Active: true},
		key.NewNode().Public(): {ID: "private-idle", CurAddr: "192.0.2.6:321", Online: true},
		key.NewNode().Public(): {ID: "private-expired", CurAddr: "192.0.2.6:321", Active: true, KeyExpiry: &expired},
	}}
	got := summarize(st, now)
	if got.Active == nil || *got.Active != 5 || got.Paths == nil || *got.Paths != (Paths{Direct4: 1, Direct6: 1, PeerRelay: 1, Unknown: 2}) {
		t.Fatal("missing or invented path evidence")
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"private", "hidden", "192.0.2", "2001:db8", "vni:"} {
		if strings.Contains(string(encoded), marker) {
			t.Fatal("path detail escaped local summary")
		}
	}
	st.Peer[key.NewNode().Public()] = &ipnstate.PeerStatus{ID: "private4", Active: true}
	if summarize(st, now).Paths != nil {
		t.Fatal("partial totals on duplicate peer")
	}
	st.Peer = nil
	if summarize(st, now).Paths != nil {
		t.Fatal("missing list reported as zero")
	}
	st.Peer = map[key.NodePublic]*ipnstate.PeerStatus{}
	if p := summarize(st, now).Paths; p == nil || *p != (Paths{}) {
		t.Fatal("empty list not distinguished")
	}
	st.Self.Expired = true
	if summarize(st, now).Paths != nil {
		t.Fatal("stale expired session")
	}
}
