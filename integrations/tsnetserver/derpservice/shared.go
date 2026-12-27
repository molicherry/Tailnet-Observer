package derpservice

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net"
	"net/netip"
	"os"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/derpipc"
	"github.com/molicherry/Tailnet-Observer/internal/runner"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

// The verifier and the runner are different OS users. Only the verifier has
// access to the VPN profile. Only the runner can sign a management request.
type linkIdentity struct {
	Name    string
	Address netip.Addr
	Node    string
	Scope   string
}

func (me identity) describe(name string) linkIdentity {
	return linkIdentity{name, me.address, d.Hash(me.id), me.scope}
}
func (me linkIdentity) valid() bool {
	return d.Name(me.Name) && me.Address.Is4() && protocol.IsTailnetIP(me.Address) &&
		d.Digest(me.Node) && d.Digest(me.Scope)
}

type localRequest struct {
	Name    string
	Manager string // hash of the configured public pin, never a destination
	Poll    bool
}

// Bound receipts to the four results emitted by the local watchdog. An
// authenticated runner still cannot put arbitrary metadata on this channel.
func (me linkIdentity) allows(r d.Poll) bool {
	if !me.valid() || !r.Report.Valid() || r.Report.Node != me.Name {
		return false
	}
	if ep := r.Report.Endpoint; ep != "" && ep != netip.AddrPortFrom(me.Address, DefaultPort).String() {
		return false
	}
	if r.Last == nil {
		return true
	}
	if !d.ID(r.Last.ID) || !d.Digest(r.Last.Digest) {
		return false
	}
	switch r.Last.Phase {
	case "awaiting_commit", "completed", "rolled_back", "failed":
		return true
	}
	return false
}

func readFrame(c net.Conn, v any) error {
	b, err := derpipc.Read(c)
	if err != nil {
		return err
	}
	return derpipc.Decode(b, v)
}

// One challenge, one typed poll and one signed result. There is no generic
// stream forwarding, no port selection, and no access to the node's LocalAPI.
func (e *Endpoint) share(ctx context.Context, c net.Conn, me identity, name string, hub Pin) (err error) {
	var open localRequest
	if readFrame(c, &open) != nil || open.Name != name || open.Manager != d.Hash(hub.String()) {
		return errNotMember
	}
	current, err := e.self(ctx)
	if err != nil || current != me || me.address == hub.Address || d.Hash(me.id) == hub.Node {
		return errNotMember
	}
	if err := derpipc.Write(c, me.describe(name)); err != nil || !open.Poll {
		return err
	}
	dst := netip.AddrPortFrom(hub.Address, BridgePort)
	id, err := e.member(ctx, me, dst.String())
	if err != nil || !hub.matches(hub.Address, id) {
		return errNotMember
	}
	remote, err := e.connect(ctx, dst, id)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, remote.Close()) }()
	stop, err := derpipc.Bound(ctx, remote)
	if err != nil {
		return err
	}
	defer stop()

	var h hello
	if readFrame(remote, &h) != nil || !d.Digest(h.Salt) {
		return errNotMember
	}
	if err := derpipc.Write(c, h); err != nil {
		return err
	}
	var r request
	if readFrame(c, &r) != nil || r.Client != name || !me.describe(name).allows(r.Poll) ||
		!d.Digest(r.Salt) || len(r.Proof) != ed25519.SignatureSize {
		return errNotMember
	}
	if err := derpipc.Write(remote, r); err != nil {
		return err
	}
	var result reply
	if readFrame(remote, &result) != nil || len(result.Proof) != ed25519.SignatureSize {
		return errNotMember
	}
	if p := result.Task.Plan; p != nil && (!p.Valid() || p.Node != name) {
		return errNotMember
	}
	// The runner verifies the proof against its own request and both nonces.
	return derpipc.Write(c, result)
}

// The local watchdog and the link survive an administrative stop of the
// DERP listener. A management outage must not shut down data forwarding.
func (s *Service) ServeShared(ctx context.Context, uid uint32, hub Pin) error {
	if _, err := ParsePin(hub.String()); err != nil || s.port != DefaultPort || uid == 0 || int(uid) == os.Geteuid() || os.Geteuid() == 0 || hub.Name == s.name {
		return errNotMember
	}
	me, err := s.private.self(ctx)
	if err != nil || s.pin != "" && s.pin != me.scope || hub.Address == me.address || hub.Node == d.Hash(me.id) {
		return errNotMember
	}
	live, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		handle := func(call context.Context, c net.Conn) error { return s.private.share(call, c, me, s.name, hub) }
		for live.Err() == nil {
			ln, handler, err := derpipc.ListenLink(uid, handle)
			if err == nil {
				err = derpipc.Serve(live, ln, handler)
			}
			if err != nil && live.Err() == nil {
				bridgeFailures.Add(1)
			}
			select {
			case <-live.Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
	}()
	defer func() { cancel(); <-done }()
	return s.Serve(live, uid)
}

type localLink struct {
	name string
	hub  Pin
	dial func(context.Context) (net.Conn, error)
}

func (l localLink) identify(ctx context.Context, wait bool) (linkIdentity, error) {
	// On boot the relay may still be reconnecting. Only wait for its socket,
	// never retry a rejected identity or replay an exchange.
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	for ctx.Err() == nil {
		c, err := l.dial(ctx)
		if err == nil {
			var me linkIdentity
			err = l.exchange(ctx, c, false, func(info linkIdentity, _ net.Conn) error {
				me = info
				return nil
			})
			if err != nil {
				return linkIdentity{}, err
			}
			return me, nil
		}
		if !wait {
			return linkIdentity{}, err
		}
		select {
		case <-ctx.Done():
			return linkIdentity{}, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return linkIdentity{}, ctx.Err()
}

func (l localLink) exchange(ctx context.Context, c net.Conn, poll bool, use func(linkIdentity, net.Conn) error) (err error) {
	defer func() { err = errors.Join(err, c.Close()) }()
	stop, err := derpipc.Bound(ctx, c)
	if err != nil {
		return err
	}
	defer stop()
	if err := derpipc.Write(c, localRequest{l.name, d.Hash(l.hub.String()), poll}); err != nil {
		return err
	}
	var me linkIdentity
	if readFrame(c, &me) != nil || !me.valid() || me.Name != l.name || me.Address == l.hub.Address || me.Node == l.hub.Node {
		return errNotMember
	}
	return use(me, c)
}

func (l localLink) pull(me linkIdentity, app link) runner.Pull {
	return func(ctx context.Context, r d.Poll) (d.Task, error) {
		if !me.allows(r) {
			return d.Task{}, errNotMember
		}
		ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		c, err := l.dial(ctx)
		if err != nil {
			return d.Task{}, err
		}
		var task d.Task
		err = l.exchange(ctx, c, true, func(current linkIdentity, c net.Conn) error {
			if current != me {
				return errNotMember
			}
			var e error
			task, e = app.fetch(ctx, c, l.hub, r)
			return e
		})
		if err != nil {
			return d.Task{}, err
		}
		return task, nil
	}
}

// SharedLink runs under the runner UID without a VPN profile or network
// access. No network socket is opened during publication of its public pin.
func SharedLink(ctx context.Context, dir, role, name string, hub Pin) (Pin, error) {
	if _, err := ParsePin(hub.String()); err != nil || !d.Name(name) || hub.Name == name || (role != "identity" && role != "pull") {
		return Pin{}, errNotMember
	}
	l := localLink{name, hub, derpipc.DialLink}
	me, err := l.identify(ctx, role == "pull")
	if err != nil {
		return Pin{}, err
	}
	app, err := newLink(ctx, me, dir)
	if err != nil {
		return Pin{}, err
	}
	defer clear(app.private)
	if app.self.Public == hub.Public {
		return Pin{}, errNotMember
	}
	if role == "identity" {
		return app.self, nil
	}
	return Pin{}, runner.Run(ctx, name, l.pull(me, app), func(ok bool) {
		if !ok {
			bridgeFailures.Add(1)
		}
	})
}
