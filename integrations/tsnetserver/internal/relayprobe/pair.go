// Package relayprobe checks private DERP forwarding using two short-lived
// application identities on a single machine. It does not implement routing.
package relayprobe

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"net"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/derpipc"
	"tailscale.com/derp"
	"tailscale.com/types/key"
)

const Payload = 1024

var errProtocol = errors.New("private relay proof failed")

type Result struct {
	Sessions  int           `json:"sessions"`
	Packets   int           `json:"packets"`
	Bytes     int           `json:"bytes"`
	RoundTrip time.Duration `json:"round_trip_ns"`
}

type Dial func(context.Context) (net.Conn, error)

// DERP's Recv sets a fresh two-minute read deadline before each frame.
// Only the owner may change deadlines here. Bound controls the underlying
// socket and can expire it even between two reads in a single Recv.
type managedConn struct{ net.Conn }

func (managedConn) SetReadDeadline(time.Time) error { return errors.ErrUnsupported }

// Pair is used serially, once per site. A failed round invalidates both
// connections. An interrupted round must never be retried on the same stream.
type Pair struct {
	conn   [2]net.Conn
	client [2]*derp.Client
	keys   [2]key.NodePublic
	valid  bool
}

func (p *Pair) Close() (err error) {
	p.valid = false
	for i, c := range p.conn {
		if c != nil {
			err = errors.Join(err, c.Close())
			p.conn[i] = nil
		}
	}
	return err
}

// Open creates exactly two authenticated sessions. No user credentials or
// payloads enter the protocol. The caller owns the pair only on success.
func Open(ctx context.Context, dial Dial) (p *Pair, sessions int, err error) {
	p = new(Pair)
	defer func() {
		if err != nil {
			err = errors.Join(err, p.Close())
			p = nil
		}
	}()
	for i := range p.conn {
		if err = ctx.Err(); err != nil {
			return
		}
		c, e := dial(ctx)
		if e != nil {
			return p, sessions, e
		}
		p.conn[i] = c
		stop, e := derpipc.Bound(ctx, c)
		if e != nil {
			return p, sessions, e
		}
		defer stop()
		private := key.NewNode()
		client, e := derp.NewClient(private, managedConn{c}, bufio.NewReadWriter(bufio.NewReader(c), bufio.NewWriter(c)), func(string, ...any) {})
		if e != nil {
			return p, sessions, errProtocol
		}
		first, e := client.Recv()
		if _, ok := first.(derp.ServerInfoMessage); e != nil || !ok {
			return p, sessions, errProtocol
		}
		p.client[i] = client
		p.keys[i] = private.Public()
		sessions++
	}
	if p.client[0].ServerPublicKey() != p.client[1].ServerPublicKey() {
		return p, sessions, errProtocol
	}
	p.valid = true
	return p, sessions, ctx.Err()
}

func (p *Pair) Round(ctx context.Context) (out Result, err error) {
	if !p.valid || ctx.Err() != nil {
		return out, errProtocol
	}
	p.valid = false
	out.Sessions = 2
	for _, c := range p.conn {
		stop, e := derpipc.Bound(ctx, c)
		if e != nil {
			return out, e
		}
		defer stop()
	}
	var data [2][Payload]byte
	for i := range data {
		if _, e := rand.Read(data[i][:]); e != nil {
			return out, e
		}
	}
	start := time.Now()
	for i, c := range p.client {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if c.Send(p.keys[1-i], data[i][:]) != nil {
			return out, errors.New("private relay send failed")
		}
		got, e := p.client[1-i].Recv()
		packet, ok := got.(derp.ReceivedPacket)
		if e != nil {
			return out, errors.New("private relay receive failed")
		}
		if !ok {
			return out, errors.New("unexpected relay frame")
		}
		if packet.Source != p.keys[i] || !bytes.Equal(packet.Data, data[i][:]) {
			return out, errProtocol
		}
		out.Packets++
		out.Bytes += Payload
	}
	out.RoundTrip = time.Since(start)
	p.valid = ctx.Err() == nil
	return out, ctx.Err()
}
