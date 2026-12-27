package derpservice

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/molicherry/Tailnet-Observer/internal/derpipc"
	"github.com/molicherry/Tailnet-Observer/internal/runner"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

// Cross-machine management is pull-only. Verify the actual Tailnet identity
// AND the pinned application key. Keys live on separate machines/volumes.
var bridgeFailures atomic.Uint64

const BridgePort = 33434

type Pin struct {
	Name    string
	Address netip.Addr
	Node    string
	Public  string
}

func (p Pin) String() string {
	return strings.Join([]string{p.Name, p.Address.String(), p.Node, p.Public}, "@")
}
func ParsePin(s string) (Pin, error) {
	parts := strings.Split(s, "@")
	if len(parts) != 4 || !d.Name(parts[0]) || !d.Digest(parts[2]) || !d.Digest(parts[3]) {
		return Pin{}, errNotMember
	}
	a, e := netip.ParseAddr(parts[1])
	if e != nil || !a.Is4() || !protocol.IsTailnetIP(a) {
		return Pin{}, errNotMember
	}
	return Pin{parts[0], a, parts[2], parts[3]}, nil
}
func (p Pin) matches(ip netip.Addr, id string) bool {
	return p.Address == ip && id != "" && p.Node == d.Hash(id)
}

type credentials struct {
	Scope string
	Seed  []byte
}
type link struct {
	self    Pin
	private ed25519.PrivateKey
}

func newLink(ctx context.Context, me linkIdentity, dir string) (link, error) {
	if !me.valid() {
		return link{}, errNotMember
	}
	path := filepath.Join(dir, "app.json")
	var creds credentials
	if e := derpipc.Load(path, &creds); errors.Is(e, os.ErrNotExist) {
		creds.Scope = me.Scope
		creds.Seed = make([]byte, ed25519.SeedSize)
		if _, e = rand.Read(creds.Seed); e != nil {
			return link{}, errNotMember
		}
		if derpipc.Save(ctx, path, creds) != nil {
			return link{}, errNotMember
		}
	} else if e != nil || len(creds.Seed) != ed25519.SeedSize || creds.Scope != me.Scope {
		return link{}, errNotMember
	}
	defer clear(creds.Seed)
	priv := ed25519.NewKeyFromSeed(creds.Seed)
	pub := hex.EncodeToString(priv.Public().(ed25519.PublicKey))
	return link{Pin{me.Name, me.Address, me.Node, pub}, priv}, nil
}

type hello struct{ Salt string }
type request struct {
	Client string
	Salt   string
	Poll   d.Poll
	Proof  []byte
}
type reply struct {
	Task  d.Task
	Proof []byte
}

func salt() (string, error) {
	var b [32]byte
	_, e := rand.Read(b[:])
	return hex.EncodeToString(b[:]), e
}
func transcript(role string, s, t Pin, serverSalt, clientSalt string, body string) []byte {
	return []byte(d.Hash([]string{d.Version, role, s.String(), t.String(), serverSalt, clientSalt, body}))
}
func verified(pin Pin, msg, signature []byte) bool {
	b, e := hex.DecodeString(pin.Public)
	return e == nil && len(b) == ed25519.PublicKeySize && ed25519.Verify(ed25519.PublicKey(b), msg, signature)
}
func (s link) exchange(ctx context.Context, c net.Conn, peer Pin, forward runner.Pull) error {
	stop, e := derpipc.Bound(ctx, c)
	if e != nil {
		return e
	}
	defer stop()
	nonce, e := salt()
	if e != nil {
		return errNotMember
	}
	if e := derpipc.Write(c, hello{nonce}); e != nil {
		return e
	}
	b, e := derpipc.Read(c)
	if e != nil {
		return e
	}
	var req request
	if derpipc.Decode(b, &req) != nil || req.Client != peer.Name || req.Poll.Report.Node != peer.Name || !d.Digest(req.Salt) ||
		!verified(peer, transcript("poll", s.self, peer, nonce, req.Salt, d.Hash(req.Poll)), req.Proof) {
		return errNotMember
	}
	task, e := forward(ctx, req.Poll)
	if e != nil {
		return e
	}
	signature := ed25519.Sign(s.private, transcript("task", s.self, peer, nonce, req.Salt, d.Hash([]any{req.Poll, task})))
	return derpipc.Write(c, reply{task, signature})
}
func (r link) fetch(ctx context.Context, c net.Conn, pin Pin, in d.Poll) (d.Task, error) {
	stop, e := derpipc.Bound(ctx, c)
	if e != nil {
		return d.Task{}, e
	}
	defer stop()
	b, e := derpipc.Read(c)
	var h hello
	if e != nil || derpipc.Decode(b, &h) != nil || !d.Digest(h.Salt) {
		return d.Task{}, errNotMember
	}
	nonce, e := salt()
	if e != nil {
		return d.Task{}, e
	}
	proof := ed25519.Sign(r.private, transcript("poll", pin, r.self, h.Salt, nonce, d.Hash(in)))
	if err := derpipc.Write(c, request{r.self.Name, nonce, in, proof}); err != nil {
		return d.Task{}, err
	}
	b, e = derpipc.Read(c)
	var res reply
	if e != nil || derpipc.Decode(b, &res) != nil || !verified(pin, transcript("task", pin, r.self, h.Salt, nonce, d.Hash([]any{in, res.Task})), res.Proof) {
		return d.Task{}, errNotMember
	}
	return res.Task, nil
}

func (e *Endpoint) Link(ctx context.Context, dir, role, name string, peers []Pin) (Pin, error) {
	me, err := e.self(ctx)
	if err != nil {
		return Pin{}, err
	}
	app, err := newLink(ctx, me.describe(name), dir)
	if err != nil {
		return Pin{}, err
	}
	defer clear(app.private)
	ids := map[string]bool{name: true}
	pins := make(map[netip.Addr]Pin)
	for _, p := range peers {
		if _, err := ParsePin(p.String()); err != nil || ids[p.Name] || pins[p.Address].Name != "" || p.Address == me.address || p.Public == app.self.Public {
			return Pin{}, errNotMember
		}
		ids[p.Name] = true
		pins[p.Address] = p
	}
	switch {
	case role == "identity" && len(pins) == 0:
		return app.self, nil
	case role == "bridge" && len(pins) > 0 && len(pins) < d.MaxNodes:
		ln, err := e.open(ctx, me, BridgePort)
		if err != nil {
			return Pin{}, err
		}
		return Pin{}, derpipc.Serve(ctx, ln, func(call context.Context, c net.Conn) error {
			a, err := netip.ParseAddrPort(c.RemoteAddr().String())
			if err != nil {
				return errNotMember
			}
			pin, ok := pins[a.Addr()]
			if !ok {
				return errNotMember
			}
			id, err := e.member(call, me, a.String())
			if err != nil || !pin.matches(a.Addr(), id) {
				return errNotMember
			}
			return app.exchange(call, c, pin, func(ctx context.Context, r d.Poll) (d.Task, error) {
				var task d.Task
				err := derpipc.Call(ctx, derpipc.RemoteSocket, r, &task)
				return task, err
			})
		})
	case role == "pull" && len(pins) == 1:
		pin := peers[0]
		dest := netip.AddrPortFrom(pin.Address, BridgePort)
		return Pin{}, runner.Run(ctx, name, func(ctx context.Context, poll d.Poll) (d.Task, error) {
			id, err := e.member(ctx, me, dest.String())
			if err != nil || !pin.matches(dest.Addr(), id) {
				return d.Task{}, errNotMember
			}
			conn, err := e.connect(ctx, dest, id)
			if err != nil {
				return d.Task{}, err
			}
			defer conn.Close()
			return app.fetch(ctx, conn, pin, poll)
		}, func(healthy bool) {
			if !healthy {
				bridgeFailures.Add(1)
			}
		})
	}
	return Pin{}, errNotMember
}
