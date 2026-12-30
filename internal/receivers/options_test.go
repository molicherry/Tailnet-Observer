package receivers

import (
	"net/netip"
	"testing"
)

func TestPrivateReceiverHintsRemainSuggestions(t *testing.T) {
	for label, want := range map[string]bool{
		"observer-server": true, "observer-server-1": true, "observer-server-999999": true,
		"observer-server-": false, "observer-server-01": false, "observer-server-a": false,
		"observer-server-1000000": false, "observer-server.lab.invalid": false, "not-observer-server": false,
	} {
		if Hint(label) != want {
			t.Errorf("unexpected hint for %q", label)
		}
	}
	a, b, c := netip.MustParseAddr("100.64.0.1"), netip.MustParseAddr("100.64.0.2"), netip.MustParseAddr("100.64.0.3")
	peers := []Peer{
		{ID: "first", HostName: "alpha", IPs: []netip.Addr{a}, Eligible: true},
		{ID: "second", DNSName: "ObServer-Server-2.lab.invalid.", IPs: []netip.Addr{b}, Eligible: true},
		{ID: "third", HostName: "bravo", IPs: []netip.Addr{c}, Eligible: true, Tags: []string{"tag:observer-server"}},
	}
	got := Options("network", "local", peers)
	if len(got) != 3 || got[0].Name != "bravo" || got[1].Name != "observer-server-2" || !got[0].Hint || !got[1].Hint || got[2].Hint || got[2].Name != "alpha" {
		t.Fatal("unexpected hint order")
	}
	pin := got[2].Pin
	if pin == [32]byte{} || Pin("network", "local", "first", a) != pin {
		t.Fatal("bad pin")
	}
	for _, changed := range [][32]byte{Pin("other", "local", "first", a), Pin("network", "other", "first", a), Pin("network", "local", "other", a), Pin("network", "local", "first", b)} {
		if changed == pin || changed == [32]byte{} {
			t.Fatal("missing identity or address binding")
		}
	}
}

func TestIgnoreAmbiguousAndNonTailnetReceivers(t *testing.T) {
	a := netip.MustParseAddr("100.64.0.1")
	p := Peer{ID: "remote", HostName: "observer-server", IPs: []netip.Addr{a}, Eligible: true}
	for _, peer := range []Peer{
		{ID: "remote"}, {ID: "hidden", IPs: []netip.Addr{a}}, {ID: "shared", IPs: []netip.Addr{netip.MustParseAddr("::ffff:100.64.0.1")}},
	} {
		if len(Options("network", "local", []Peer{p, peer})) != 0 {
			t.Fatal("duplicate address or ID")
		}
	}
	for _, alter := range []func(*Peer){
		func(q *Peer) { q.Eligible = false }, func(q *Peer) { q.ID = "local" }, func(q *Peer) { q.HostName = "not safe" },
		func(q *Peer) { q.ID = "bad id" }, func(q *Peer) { q.IPs = []netip.Addr{netip.MustParseAddr("192.0.2.1")} },
		func(q *Peer) { q.IPs = []netip.Addr{a, netip.MustParseAddr("100.64.0.2")} },
	} {
		q := p
		alter(&q)
		if len(Options("network", "local", []Peer{q})) != 0 {
			t.Fatal("ineligible peer suggested")
		}
	}
}
