package androidfull

import (
	"context"
	"net/netip"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

type Echo struct {
	At      int64
	Outcome string
	RTT     *float64
}
type Probe struct {
	Key, Name         string
	Received, Timeout int
	Loss              *float64
	Results           []Echo
}
type echoEngine interface {
	ObserverICMPEcho(context.Context, netip.Addr, netip.Addr, string) (time.Duration, bool, error)
}
type echoSource interface {
	echo(context.Context, echoPair) (time.Duration, bool, error)
}
type echoPair struct {
	id       string
	src, dst netip.Addr
}

func (c *core) echo(ctx context.Context, p echoPair) (time.Duration, bool, error) {
	e, ok := c.server.Sys().Engine.GetOK()
	observed, supported := e.(echoEngine)
	if !ok || !supported {
		return 0, false, errUnavailable
	}
	return observed.ObserverICMPEcho(ctx, p.src, p.dst, p.id)
}
func echoDestination(s status, t target, id string) (echoPair, bool) {
	if s.state != "ready" || s.identity != t.Origin || id == s.Self || id == t.Node || !ingest.ValidID(id) {
		return echoPair{}, false
	}
	src, err := netip.ParseAddr(s.node.Binding.TailnetIPv4)
	if err != nil || !src.Is4() || !privateAddress(src.String()) {
		return echoPair{}, false
	}
	var dst netip.Addr
	s.each(func(p protocol.PeerLinkSample, o peerOptions) {
		if o.ID != id || !eligible(p) {
			return
		}
		for _, addr := range p.PeerTailnetIPs {
			ip, err := netip.ParseAddr(addr)
			if err == nil && ip.Is4() && ip != src && privateAddress(addr) {
				dst = ip
			}
		}
	})
	return echoPair{id, src, dst}, dst.IsValid()
}

type sampling struct {
	focus   []string
	ready   atomic.Bool
	events  chan lite.EchoSample
	results [2][]Echo
}

func (p *sampling) permit(enable bool) {
	if p != nil {
		p.ready.Store(enable)
	}
}
func (p *sampling) diagnostics(root string, b bound) *lite.EmbeddedDiagnostics {
	if p == nil {
		return nil
	}
	return &lite.EmbeddedDiagnostics{Ledger: filepath.Join(root, "echo.sqlite"), FullEcho: true,
		PairedEcho: len(p.focus) == 2, Focus: slices.Clone(p.focus), EchoSamples: p.events, DERPAfter: time.Minute,
		Ping: func(ctx context.Context, id string) (protocol.PathType, time.Duration, error) {
			const path = protocol.PathTypeUnknown
			source, ok := b.src.(echoSource)
			if !ok || !slices.Contains(p.focus, id) || !p.ready.Load() || ctx.Err() != nil {
				return path, 0, errUnavailable
			}
			before, err := b.src.status(ctx)
			pair, valid := echoDestination(before, b.target, id)
			if err != nil || !valid || !p.ready.Load() {
				return path, 0, errUnavailable
			}
			delay, timeout, err := source.echo(ctx, pair)
			if err != nil || !p.ready.Load() {
				return path, 0, errUnavailable
			}
			after, err := b.src.status(ctx)
			check, valid := echoDestination(after, b.target, id)
			if err != nil || !valid || check != pair || ctx.Err() != nil || !p.ready.Load() {
				return path, 0, errUnavailable
			}
			if timeout && delay == 0 {
				return path, 0, lite.ErrEchoTimeout
			}
			if timeout || delay <= 0 {
				return path, 0, errUnavailable
			}
			return path, delay, nil
		}}
}
func (p *sampling) record(e lite.EchoSample) {
	n := 0
	if e.Second {
		n++
	}
	if n >= len(p.focus) {
		return
	}
	item := Echo{At: e.At.UnixMilli(), Outcome: e.Outcome}
	if e.Outcome == ingest.ProbeReceived {
		if e.RTT <= 0 {
			return
		}
		ms := float64(e.RTT) / float64(time.Millisecond)
		item.RTT = &ms
	}
	p.results[n] = append(p.results[n], item)
	if len(p.results[n]) > 12 {
		p.results[n] = slices.Delete(p.results[n], 0, 1)
	}
}
func probeView(key, name string, results []Echo) Probe {
	v := Probe{Key: key, Name: name, Results: slices.Clone(results)}
	for _, r := range results {
		switch r.Outcome {
		case ingest.ProbeReceived:
			v.Received++
		case ingest.ProbeTimeout:
			v.Timeout++
		}
	}
	if n := v.Received + v.Timeout; n > 0 {
		rate := 100 * float64(v.Timeout) / float64(n)
		v.Loss = &rate
	}
	return v
}
func (c *Client) probeView(s status, v *View) {
	m := c.monitor
	if m == nil || m.target.Origin != c.session {
		return
	}
	state := m.view().State
	if state == "denied" || state == "rejected" || state == "storageError" {
		m.sampling.permit(false)
		return
	}
	if state == "reporting" {
		for i := range v.Peers {
			if _, ok := echoDestination(s, m.target, v.Peers[i].id); ok {
				v.Peers[i].ProbeEligible = true
			}
		}
	}
	p := m.sampling
	if p == nil {
		return
	}
	p.permit(state == "reporting")
	for n := len(p.events); n > 0; n-- {
		p.record(<-p.events)
	}
	for i, id := range p.focus {
		name := "暂时不可用"
		for _, peer := range v.Peers {
			if peer.id == id {
				name = peer.Name
				break
			}
		}
		v.Probes = append(v.Probes, probeView(c.ref("peer", id), name, p.results[i]))
	}
}
func (c *Client) selectProbes(s status, a action) error {
	m := c.monitor
	if m == nil || m.target.Origin != s.identity || c.attached == 0 || c.attached != c.plan.ID {
		return errUnavailable
	}
	switch m.view().State {
	case "denied", "rejected", "storageError":
		return errUnavailable
	}
	var next *sampling
	if a.Kind == "probe" {
		if m.view().State != "reporting" {
			return errUnavailable
		}
		var focus []string
		if a.Enabled && m.sampling != nil {
			focus = slices.Clone(m.sampling.focus)
		}
		if len(focus) > 1 {
			return errUnavailable
		}
		var selected string
		for _, peer := range s.node.Peers {
			if c.ref("peer", peer.PeerNodeID) == a.Key {
				selected = peer.PeerNodeID
			}
		}
		focus = append(focus, selected)
		if !lite.ValidDiagnosticTargets(s.Self, m.target.Node, focus, time.Minute) {
			return errUnavailable
		}
		for _, id := range focus {
			if _, ok := echoDestination(s, m.target, id); !ok {
				return errUnavailable
			}
		}
		next = &sampling{focus: focus, events: make(chan lite.EchoSample, 24)}
		next.permit(true)
	} else if a.Kind != "passive" || m.sampling == nil {
		return errUnavailable
	}
	m.stop()
	c.monitor = beginMonitor(c.ctx, c.root, bound{c.engine, m.target}, false, next)
	return nil
}
