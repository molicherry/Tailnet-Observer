package windowsfull

import (
	"bytes"
	"io"
	"net/netip"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// PacketGrant is a single-use native request. TOQ1 cannot be interpreted
// as a monitoring action or as permission to enroll or switch a writer.
// There are no URL, hostname, network interface or packet-size fields.
type PacketGrant struct {
	Binding   MonitorHello
	Peer      string
	Address   netip.Addr
	Witness   [32]byte
	SystemDNS bool
}

const PacketGrantSize = 36 + 1 + 4 + 32 + 128

func (g PacketGrant) Frame() ([]byte, error) {
	if string(g.Binding[:4]) != "TOF1" || bytes.Equal(g.Binding[4:], make([]byte, 32)) ||
		g.Witness == [32]byte{} || !ingest.ValidID(g.Peer) || !g.Address.Is4() || !protocol.IsTailnetIP(g.Address) {
		return nil, errMonitorFrame
	}
	p := make([]byte, PacketGrantSize)
	copy(p, g.Binding[:])
	copy(p, "TOQ1")
	if g.SystemDNS {
		p[36] = 1
	}
	ip := g.Address.As4()
	copy(p[37:41], ip[:])
	copy(p[41:73], g.Witness[:])
	copy(p[73:], g.Peer)
	return p, nil
}

func ReadPacketGrant(in io.Reader) (PacketGrant, error) {
	var p [PacketGrantSize]byte
	if _, e := io.ReadFull(in, p[:]); e != nil || string(p[:4]) != "TOQ1" {
		return PacketGrant{}, errMonitorFrame
	}
	g := PacketGrant{Address: netip.AddrFrom4([4]byte(p[37:41])), SystemDNS: p[36] == 1,
		Witness: [32]byte(p[41:73]), Peer: string(bytes.TrimRight(p[73:], "\x00"))}
	copy(g.Binding[:], p[:36])
	copy(g.Binding[:], "TOF1")
	wire, e := g.Frame()
	if e != nil || !bytes.Equal(p[:], wire) {
		return PacketGrant{}, errMonitorFrame
	}
	return g, nil
}
