//go:build integration && observer_derp_lab && observer_full && ts_omit_logtail

package derpservice

import (
	"bytes"
	"strconv"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/fullpath"
)

// Exercise the same read and projection used by the Full clients. The lab
// contains only synthetic devices. Never include the peer's identity in
// assertion messages or present a probe improvement as business throughput.
func (p *pathLab) choiceBook() *fullpath.Book {
	p.t.Helper()
	client, err := p.a.LocalClient()
	if err != nil {
		p.t.Fatal("preset local client unavailable")
	}
	st, err := client.Status(p.ctx)
	if err != nil || st.Self == nil || st.CurrentTailnet == nil || string(st.Self.ID) != p.src.id {
		p.t.Fatal("preset network unavailable")
	}
	var members []fullpath.Member
	for k, n := range st.Peer {
		if n == nil || (string(n.ID) != p.dst.id && string(n.ID) != p.site.id) {
			continue
		}
		for _, ip := range n.TailscaleIPs {
			if ip.Is4() {
				members = append(members, fullpath.Member{Node: string(n.ID), Key: k.String(), Name: n.HostName, IP: ip, Online: n.Online && !n.Expired})
			}
		}
	}
	book := fullpath.NewBook(string(st.CurrentTailnet.StableID), p.src.id, strconv.FormatUint(uint64(st.Self.UserID), 10), members)
	if book == nil || len(members) != 2 {
		p.t.Fatal("preset identity missing")
	}
	return book
}

func (p *pathLab) clientPath() (fullpath.Snapshot, fullpath.View) {
	p.t.Helper()
	c, e := p.a.LocalClient()
	if e != nil {
		p.t.Fatal("client unavailable")
	}
	s, e := fullpath.Read(p.ctx, c.DoLocalRequest, p.src.id)
	if e != nil || len(s.Paths) != 1 || len(s.Paths[0].Relays) != 1 {
		p.t.Fatal("expected one active candidate")
	}
	views, ok := s.Refs(map[string]string{p.site.id: "first-site", p.dst.id: "destination"})
	if !ok || len(views) != 1 || views[0].Progress != nil || views[0].Peer != "destination" || views[0].Relays[0].ID != "first-site" {
		p.t.Fatal("unverified client projection")
	}
	return s, views[0]
}

func (p *pathLab) rememberManual() []byte {
	p.t.Helper()
	s, v := p.clientPath()
	if v.Mode != "manual" || v.Relay != "first-site" || v.Delta != nil {
		p.t.Fatal("invented a manual quality comparison")
	}
	raw, err := p.choiceBook().Save(nil, s, p.dst.id, time.Now())
	if err != nil {
		p.t.Fatal("could not save a current mutual choice")
	}
	for _, blocked := range []string{p.site.id, p.dst.id, p.dst.address.String(), p.site.address.String(), "first-site", "destination", "lab-relay", "lab-bob"} {
		if bytes.Contains(raw, []byte(blocked)) {
			p.t.Fatal("unnecessary identifier in preset record")
		}
	}
	return raw
}

func (p *pathLab) reviewManual(raw []byte) {
	p.t.Helper()
	// A freshly read network map and different UI handles represent the
	// next UI process. Reading the stored choice cannot restore consent.
	book := p.choiceBook()
	items, err := book.List(raw, map[string]string{p.site.id: "new-site", p.dst.id: "new-peer"}, time.Now())
	if err != nil || len(items.Items) != 1 || items.Hidden != 0 {
		p.t.Fatal("preset no longer resolves")
	}
	item := items.Items[0]
	if item.Mode != "manual" || item.Peer != "new-peer" || len(item.Relays) != 1 || item.Relays[0] != "new-site" {
		p.t.Fatal("stale presentation handles")
	}
	hidden, e := book.List(raw, map[string]string{p.dst.id: "new-peer"}, time.Now())
	if e != nil || len(hidden.Items) != 0 || hidden.Hidden != 1 || len(p.request(p.a, "", 200)) != 0 || p.view(p.b).Relay != "" {
		p.t.Fatal("a preset cannot grant consent or excuse an absent candidate")
	}
}

func (p *pathLab) checkAdvantage(fault string) {
	p.t.Helper()
	p.wait(8*time.Second, "comparable measured path pair", func() bool {
		_, v := p.clientPath()
		if v.Mode != "auto" || v.Relay != "first-site" || v.Hints == nil {
			p.t.Fatal("no longer an auto-selected relay")
		}
		d := v.Delta
		direct, site := v.Direct, v.Relays[0].Quality
		if d == nil {
			return false
		}
		if direct.RTT == nil || site.RTT == nil || direct.Loss == nil || site.Loss == nil || direct.Jitter == nil || site.Jitter == nil ||
			d.Rounds != direct.Sent || d.Rounds != site.Sent || d.Rounds < 6 ||
			d.RTT != *site.RTT-*direct.RTT || d.Loss != *site.Loss-*direct.Loss || d.Jitter != *site.Jitter-*direct.Jitter ||
			d.Summary() == "" {
			p.t.Fatal("wrong lane, direction, units or measurement window")
		}
		if (fault == "latency" && d.RTT >= 0) || (fault == "loss" && d.Loss >= 0) || (fault == "jitter" && d.Jitter >= 0) {
			p.t.Fatal("the selected relay did not improve the injected impairment")
		}
		return true
	})
}
