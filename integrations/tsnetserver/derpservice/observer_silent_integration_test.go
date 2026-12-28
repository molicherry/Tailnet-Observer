//go:build integration && observer_derp_lab && observer_full && ts_omit_logtail

package derpservice

import (
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// Discard replies only on the synthetic site's egress. Neither side
// receives a FIN or an explicit PeerGone message to trigger the fallback.
type silentRelay struct {
	net.Listener
	muted     atomic.Bool
	discarded atomic.Int64
}

func (l *silentRelay) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &muteWrites{Conn: c, site: l}, nil
}

type muteWrites struct {
	net.Conn
	site *silentRelay
}

func (c *muteWrites) Write(b []byte) (int, error) {
	if c.site.muted.Load() {
		c.site.discarded.Add(int64(len(b)))
		return len(b), nil
	}
	return c.Conn.Write(b)
}

func TestObserverPathSilentSite(t *testing.T) {
	var relay silentRelay
	p := newPathLabWithRelay(t, true, func(ln net.Listener) net.Listener {
		relay.Listener = ln
		return &relay
	})
	p.wait(15*time.Second, "initial direct traffic", func() bool {
		p.transfer(128)
		kind, label := p.selected()
		return kind == "direct_ipv4" && label == ""
	})
	p.request(p.a, "manual", 200, p.site.id)
	p.request(p.b, "assist", 200, p.site.id)
	p.waitManual(31*time.Second, "manual handover from working direct path")
	p.verifyFrames()
	if kind, label := p.selected(); kind != "derp" || label != "private/lab-relay" {
		t.Fatal("did not observe a private path before the outage")
	}

	// Expiry must take precedence over the 20 s preference hold. Check
	// both peers, keeping the underlying client and relay connections open.
	start := time.Now()
	relay.muted.Store(true)
	p.wait(8*time.Second, "silent relay expiry", func() bool {
		curr := p.relay.counters()
		if curr == nil || curr.Clients != 2 || curr.Denied != 0 {
			t.Fatal("connection or authorization changed during the silent fault")
		}
		return p.view(p.a).Relay == "" && p.view(p.b).Relay == ""
	})
	if relay.discarded.Load() == 0 {
		t.Fatal("no suppressed relay data")
	}
	t.Logf("silent site expired on both peers in %s while both sessions remained open", time.Since(start).Round(time.Millisecond))
	a, b := p.view(p.a), p.view(p.b)
	p.echo()
	x, y := p.view(p.a), p.view(p.b)
	if kind, label := p.selected(); kind != "direct_ipv4" || label != "" || a.Sent != x.Sent || b.Sent != y.Sent || x.Relay != "" || y.Relay != "" {
		t.Fatal("original TCP stream did not return to direct")
	}

	// Withdrawing the assisting peer's permission while the service is
	// silent must prevent the existing manual request from reviving.
	p.request(p.b, "off", 200)
	relay.muted.Store(false)
	p.wait(26*time.Second, "no implicit reapproval after recovery", func() bool {
		p.transfer(128)
		after := p.view(p.a)
		if after.Relay != "" || after.Sent != x.Sent || len(p.request(p.b, "", 200)) != 0 {
			t.Fatal("traffic moved after the peer withdrew consent")
		}
		return after.Relays[0].State == "waiting_peer" && p.relay.counters().Clients == 1
	})
	p.request(p.b, "assist", 200, p.site.id)
	p.waitManual(31*time.Second, "fresh approval on restored site")
	p.verifyFrames()
	p.request(p.a, "off", 200)
	p.request(p.b, "off", 200)
	p.echo()
	if p.fabric.failed.Load() {
		t.Fatal("synthetic transport error")
	}
}
