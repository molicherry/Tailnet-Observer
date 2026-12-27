package derpservice

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"net"
	"net/netip"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/derpipc"
	"tailscale.com/derp"
	"tailscale.com/types/key"
)

// A probe exercises two application identities on one authorized source.
// It is not evidence of a route change or a two-site performance gain.
type ProbeResult struct {
	Sessions  int           `json:"sessions"`
	Packets   int           `json:"packets"`
	Bytes     int           `json:"bytes"`
	RoundTrip time.Duration `json:"round_trip_ns"`
}

func (e *Endpoint) Probe(ctx context.Context, target netip.AddrPort) (ProbeResult, error) {
	return ProbePair(ctx, func(ctx context.Context) (net.Conn, error) {
		return e.connect(ctx, target, "")
	})
}

// ProbePair is also used by field tests with platform-specific pinned dialers.
// Only fresh random payloads are sent. No input bytes are accepted.
func ProbePair(parent context.Context, dial func(context.Context) (net.Conn, error)) (out ProbeResult, err error) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	var clients [2]*derp.Client
	var keys [2]key.NodePublic
	for i := range clients {
		conn, e := dial(ctx)
		if e != nil {
			return out, e
		}
		defer func() { err = errors.Join(err, conn.Close()) }()
		stop, e := derpipc.Bound(ctx, conn)
		if e != nil {
			return out, e
		}
		defer stop()
		private := key.NewNode()
		c, e := derp.NewClient(private, conn, bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn)), func(string, ...any) {})
		if e != nil {
			return out, errNotMember
		}
		first, e := c.Recv()
		if _, ok := first.(derp.ServerInfoMessage); e != nil || !ok {
			return out, errNotMember
		}
		clients[i] = c
		keys[i] = private.Public()
		out.Sessions++
	}
	if clients[0].ServerPublicKey() != clients[1].ServerPublicKey() {
		return out, errNotMember
	}
	start := time.Now()
	for i, c := range clients {
		payload := make([]byte, 1024)
		if _, e := rand.Read(payload); e != nil {
			return out, e
		}
		if c.Send(keys[1-i], payload) != nil {
			return out, errNotMember
		}
		got, e := clients[1-i].Recv()
		packet, ok := got.(derp.ReceivedPacket)
		if !ok || e != nil || packet.Source != keys[i] || !bytes.Equal(packet.Data, payload) {
			return out, errNotMember
		}
		out.Packets++
		out.Bytes += len(payload)
	}
	out.RoundTrip = time.Since(start)
	return out, ctx.Err()
}
