package derpservice

import (
	"bufio"
	"context"
	"errors"
	"expvar"
	"net"
	"sync"
	"sync/atomic"
	"time"

	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
	"tailscale.com/derp/derpserver"
	"tailscale.com/metrics"
	"tailscale.com/types/key"
)

const maxSessions = 128
const recheck = 20 * time.Second

type plane struct {
	listener net.Listener
	server   *derpserver.Server
	values   *metrics.Set
	since    int64
	denied   atomic.Int64
	cancel   context.CancelFunc
	done     chan error
}

func startPlane(ctx context.Context, ln net.Listener, member func(context.Context, string) (string, error), interval time.Duration) *plane {
	live, cancel := context.WithCancel(ctx)
	s := derpserver.New(key.NewNode(), func(string, ...any) {})
	s.SetVerifyClientURLFailOpen(false)
	s.SetTCPWriteTimeout(20 * time.Second)
	p := &plane{listener: ln, server: s, values: s.ExpVar(false).(*metrics.Set), since: time.Now().Unix(), cancel: cancel, done: make(chan error, 1)}
	go func() { p.done <- p.serve(live, member, interval); close(p.done) }()
	return p
}

func (p *plane) serve(ctx context.Context, member func(context.Context, string) (string, error), interval time.Duration) (err error) {
	var sessions sync.WaitGroup
	slots := make(chan struct{}, maxSessions)
	stop := context.AfterFunc(ctx, func() { p.listener.Close() })
	defer func() {
		p.cancel()
		stop()
		p.listener.Close()
		sessions.Wait()
		err = errors.Join(err, p.server.Close())
	}()
	for {
		c, e := p.listener.Accept()
		if e != nil {
			if ctx.Err() != nil {
				return nil
			}
			return e
		}
		select {
		case slots <- struct{}{}:
			sessions.Add(1)
			go func() {
				defer sessions.Done()
				defer func() { <-slots }()
				p.admit(ctx, c, member, interval)
			}()
		default:
			p.denied.Add(1)
			c.Close()
		}
	}
}

// Only a verified stream can enter the DERP protocol. The network identity
// is the WireGuard peer proven by both local WhoIs queries, never a value
// claimed in a DERP frame. Clients use disposable application keys. Neither
// side needs to extract or reuse the device's WireGuard private key.
func (p *plane) admit(ctx context.Context, c net.Conn, member func(context.Context, string) (string, error), interval time.Duration) {
	remote := c.RemoteAddr().String()
	id, err := member(ctx, remote)
	if err != nil || id == "" || ctx.Err() != nil {
		p.denied.Add(1)
		c.Close()
		return
	}
	live, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-live.Done():
				c.Close()
				return
			case <-t.C:
				current, err := member(live, remote)
				if err != nil || current != id {
					if live.Err() == nil {
						p.denied.Add(1)
					}
					c.Close()
					return
				}
			}
		}
	}()
	p.server.Accept(live, c, bufio.NewReadWriter(bufio.NewReader(c), bufio.NewWriter(c)), remote)
	cancel()
	<-done
}
func (p *plane) close() error {
	p.cancel()
	return <-p.done
}

func (p *plane) counters() *d.Counters {
	out := d.Counters{Denied: p.denied.Load()}
	for name, dest := range map[string]*int64{
		"gauge_current_connections": &out.Clients, "bytes_received": &out.In, "bytes_sent": &out.Out, "packets_received": &out.Received, "packets_sent": &out.Sent,
	} {
		v, ok := p.values.Get(name).(*expvar.Int)
		if !ok {
			return nil
		}
		*dest = v.Value()
	}
	return &out
}
