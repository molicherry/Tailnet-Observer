package windowsfull

import (
	"bytes"
	"net/netip"
	"testing"
)

func TestPacketGrantDisjointAndCanonical(t *testing.T) {
	for _, dns := range []bool{false, true} {
		g := PacketGrant{Binding: MonitorHello{'T', 'O', 'F', '1', 13}, Peer: "node-two", Address: netip.MustParseAddr("100.64.1.2"), Witness: [32]byte{99}, SystemDNS: dns}
		p, e := g.Frame()
		if e != nil || len(p) != PacketGrantSize {
			t.Fatal(e)
		}
		out, e := ReadPacketGrant(bytes.NewReader(p))
		if out != g || e != nil {
			t.Fatal("grant changed")
		}
		if _, _, _, e := ReadMonitorSession(bytes.NewReader(p)); e == nil {
			t.Fatal("packet grant opened writer")
		}
		for i := range p {
			if _, e := ReadPacketGrant(bytes.NewReader(p[:i])); e == nil {
				t.Fatal("accepted truncation", i)
			}
		}
		for _, mutate := range []func([]byte){
			func(b []byte) { copy(b, "TOF1") }, func(b []byte) { copy(b, "TOV4") }, func(b []byte) { clear(b[4:36]) },
			func(b []byte) { b[36] = 2 }, func(b []byte) { b[37] = 127 }, func(b []byte) { clear(b[41:73]) },
			func(b []byte) { b[74] = 0 }, func(b []byte) { b[len(b)-1] = 'x' }, func(b []byte) { clear(b[73:]) },
		} {
			wire := bytes.Clone(p)
			mutate(wire)
			if _, e := ReadPacketGrant(bytes.NewReader(wire)); e == nil {
				t.Fatal("accepted corrupt grant")
			}
		}
	}
}
