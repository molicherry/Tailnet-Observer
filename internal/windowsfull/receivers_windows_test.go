package windowsfull

import (
	"bytes"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

func TestReceiverCandidatesUseLabelsOnlyAsHints(t *testing.T) {
	addr := func(n byte) netip.Addr { return netip.AddrFrom4([4]byte{100, 64, 9, n}) }
	peer := func(n byte, name string) ReceiverPeer {
		return ReceiverPeer{ID: "peer-" + string('a'+n), DNSName: name + ".lab.invalid.", HostName: name,
			Eligible: true, IPs: []netip.Addr{addr(n), netip.MustParseAddr("fd7a:115c:a1e0::8")}}
	}
	ordinary := peer(1, "desktop")
	tagged := peer(2, "host")
	tagged.Tags = []string{"tag:observer-server"}
	renamed := peer(3, "alias")
	renamed.HostName = "OBSERVER-SERVER"
	candidates := []ReceiverPeer{ordinary, tagged, renamed, peer(4, "Observer-Server"), peer(5, "observer-server-1")}
	got := ReceiverOptions("net", "local", candidates)
	if len(got) != 5 {
		t.Fatalf("count %d", len(got))
	}
	for i, n := range []byte{3, 2, 4, 5, 1} {
		src := candidates[n-1]
		short, _, _ := strings.Cut(src.DNSName, ".")
		if got[i].IP != addr(n) || got[i].Hint != (i < 4) || got[i].Name != strings.ToLower(short) ||
			strings.Contains(got[i].Name, ".") || got[i].Pin != ReceiverPin("net", "local", src.ID, addr(n)) {
			t.Fatalf("bad option %d", i)
		}
	}
	for _, bad := range []string{"other-observer-server", "observer-server-", "observer-server-0", "observer-server-001", "observer-server-3x", "observer-server-1234567", "observer-server.local", "observer"} {
		if receiverHint(bad) {
			t.Fatalf("loose match %q", bad)
		}
	}
	withoutDNS := peer(6, "custom")
	withoutDNS.DNSName = ""
	withoutDNS.Tags = []string{"tag:observer-server-dev"}
	if got := ReceiverOptions("net", "local", []ReceiverPeer{withoutDNS}); len(got) != 1 || got[0].Hint || got[0].Name != "custom" {
		t.Fatal("manual option without DNS")
	}
	for _, mutate := range []func(*ReceiverPeer){
		func(p *ReceiverPeer) { p.Eligible = false },
		func(p *ReceiverPeer) { p.ID = "local" },
		func(p *ReceiverPeer) { p.ID = "" },
		func(p *ReceiverPeer) { p.DNSName = "bad/input" },
		func(p *ReceiverPeer) { p.DNSName = p.ID },
		func(p *ReceiverPeer) { p.DNSName = "tskey-hidden" },
		func(p *ReceiverPeer) { p.IPs = nil },
		func(p *ReceiverPeer) { p.IPs = []netip.Addr{addr(8), addr(9)} },
		func(p *ReceiverPeer) { p.IPs = []netip.Addr{netip.MustParseAddr("192.0.2.9")} },
		func(p *ReceiverPeer) { p.IPs = []netip.Addr{netip.MustParseAddr("::ffff:100.64.0.5")} },
	} {
		p := peer(9, "observer-server")
		mutate(&p)
		if len(ReceiverOptions("net", "local", []ReceiverPeer{p})) != 0 {
			t.Fatal("ineligible option")
		}
	}
	for _, collision := range []ReceiverPeer{{ID: ordinary.ID}, {ID: "other", IPs: ordinary.IPs}} {
		if len(ReceiverOptions("net", "local", []ReceiverPeer{ordinary, collision})) != 0 {
			t.Fatal("ambiguous peer")
		}
	}
	if len(ReceiverOptions("", "local", candidates)) != 0 || len(ReceiverOptions("net", "", candidates)) != 0 {
		t.Fatal("incomplete local identity")
	}
}

func TestReceiverRequestIsBoundAndDisjoint(t *testing.T) {
	ip := netip.MustParseAddr("100.64.3.7")
	pin := ReceiverPin("net", "local", "remote", ip)
	for _, other := range [][32]byte{
		{}, ReceiverPin("other", "local", "remote", ip), ReceiverPin("net", "other", "remote", ip),
		ReceiverPin("net", "local", "other", ip), ReceiverPin("net", "local", "remote", ip.Next()),
	} {
		if other == pin {
			t.Fatal("binding missing")
		}
	}
	hello := MonitorHello{'T', 'O', 'F', '1', 1}
	for _, target := range []MonitorTarget{{Discover: true}, {IP: ip, Receiver: pin}} {
		for _, versioned := range []bool{false, true} {
			encode := MonitorRequest
			if versioned {
				encode = VersionedMonitorRequest
			}
			frame, err := encode(hello, target)
			if err != nil {
				t.Fatal(err)
			}
			if target.Discover && (frame[3] != '7' || len(frame) != len(hello)) || !target.Discover && (frame[3] != '8' || len(frame) != len(hello)+36) {
				t.Fatal("unexpected frame size")
			}
			h, got, v, err := ReadMonitorSession(bytes.NewReader(frame))
			if err != nil || hello != h || got != target || v != versioned {
				t.Fatal("lost binding")
			}
			for end := range frame {
				if _, _, _, err := ReadMonitorSession(bytes.NewReader(frame[:end])); err == nil {
					t.Fatal("truncated request")
				}
			}
			if !target.Discover {
				for _, start := range []int{len(hello), len(hello) + 4} {
					bad := slices.Clone(frame)
					clear(bad[start:])
					if start == len(hello) {
						copy(bad[start+4:], pin[:])
					}
					if _, _, _, err := ReadMonitorSession(bytes.NewReader(bad)); err == nil {
						t.Fatal("missing address or binding")
					}
				}
			}
		}
	}
	for _, target := range []MonitorTarget{
		{Discover: true, IP: ip}, {Discover: true, Renew: true}, {Discover: true, Focus: "x"},
		{Discover: true, Startup: MonitorStartup{Mode: StartupQuery, Account: [32]byte{2}}},
		{Discover: true, IP: ip, Receiver: pin}, {Receiver: pin}, {Receiver: pin, IP: ip, Domain: "lab.invalid"},
		{Receiver: pin, IP: ip, Renew: true}, {Receiver: pin, IP: ip, EchoResults: true}, {Receiver: pin, IP: ip, Focus: "remote"},
		{Receiver: pin, IP: netip.MustParseAddr("192.0.2.1")}, {Receiver: pin, IP: netip.MustParseAddr("fd7a:115c:a1e0::1")},
	} {
		if _, err := MonitorRequest(hello, target); err == nil || target.Valid() {
			t.Fatal("mixed request")
		}
	}
}

func TestReceiverResultCanonicalFrames(t *testing.T) {
	pins := [][32]byte{{1}, {2}, {3}, {4}}
	for _, r := range []ReceiverResult{{}, {Existing: true}, {Verified: pins[:1]}, {Verified: pins}} {
		b, err := r.Frame()
		if err != nil || len(b) != ReceiverFrameSize {
			t.Fatal("missing response")
		}
		got, err := ReadReceivers(b)
		if err != nil || got.Existing != r.Existing || !slices.Equal(got.Verified, r.Verified) {
			t.Fatal("round trip")
		}
		for end := range b {
			if _, err := ReadReceivers(b[:end]); err == nil {
				t.Fatal("truncated result")
			}
		}
	}
	for _, r := range []ReceiverResult{{Existing: true, Verified: pins}, {Verified: [][32]byte{{}}}, {Verified: [][32]byte{{1}, {1}}}, {Verified: append(slices.Clone(pins), [32]byte{5})}} {
		if _, err := r.Frame(); err == nil {
			t.Fatal("invalid response")
		}
	}
	for _, mutate := range []func([]byte){
		func(b []byte) { b[0] = 'K' }, func(b []byte) { b[1] = 255 }, func(b []byte) { b[1] = 5 },
		func(b []byte) { b[1] = 0 }, func(b []byte) { b[1] = 2 }, func(b []byte) { b[1] = 2; b[34] = 1 },
		func(b []byte) { b[len(b)-1] = 7 },
	} {
		b, err := (ReceiverResult{Verified: pins[:1]}).Frame()
		if err != nil {
			t.Fatal(err)
		}
		mutate(b)
		if _, err := ReadReceivers(b); err == nil {
			t.Fatal("noncanonical response")
		}
	}
}
