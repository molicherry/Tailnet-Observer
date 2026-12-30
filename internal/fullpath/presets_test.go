package fullpath

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func presetInputs() ([]Member, map[string]string) {
	return []Member{
		{Node: "destination", Key: "public-sample-A", Name: "printer", IP: netip.MustParseAddr("100.64.0.1"), Online: true},
		{Node: "trusted", Key: "public-sample-B", Name: "preferred", IP: netip.MustParseAddr("100.64.0.2"), Online: true},
		{Node: "second", Key: "public-sample-C", Name: "alternate", IP: netip.MustParseAddr("100.64.0.3"), Online: true},
	}, map[string]string{"destination": "peer1", "trusted": "lane1", "second": "lane2"}
}

func TestOnlyPinnedCurrentChoicesCanBeSaved(t *testing.T) {
	m, refs := presetInputs()
	s := pendingPath()
	now := time.Unix(s.Paths[0].Updated, 0)
	b := NewBook("network", "self", "profile", m)
	raw, e := b.Save(nil, s, "destination", now)
	if e != nil {
		t.Fatal(e)
	}
	for _, secret := range []string{"network", "self", "profile", "destination", "trusted", "printer", "public-sample", "100.64.", "slow", "jitter", "peer1", "lane2"} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatalf("stored %s", secret)
		}
	}
	check := func(b *Book, raw []byte, refs map[string]string, now time.Time, visible int, hidden int) {
		t.Helper()
		v, e := b.List(raw, refs, now)
		if e != nil || len(v.Items) != visible || v.Hidden != hidden {
			t.Fatalf("unexpected draft %+v %v", v, e)
		}
		if visible > 0 {
			r := v.Items[0]
			if r.Peer != "peer1" || r.Mode != "auto" || !slices.Equal(r.Relays, []string{"lane1", "lane2"}) {
				t.Fatal("draft altered")
			}
		}
	}
	check(b, raw, refs, now, 1, 0)
	check(b, raw, refs, now.Add(PresetLifetime-time.Nanosecond), 1, 0)
	check(b, raw, refs, now.Add(PresetLifetime), 0, 1)
	for _, alter := range []func(*Member){
		func(v *Member) { v.Online = false }, func(v *Member) { v.Node = "replaced" }, func(v *Member) { v.IP = v.IP.Next().Next().Next() },
		func(v *Member) { v.Key = "rotated" }, func(v *Member) { v.Name = "changed" }, func(v *Member) { v.Key = m[0].Key },
		func(v *Member) { v.IP = m[0].IP }, func(v *Member) { v.Name = m[0].Name },
	} {
		other := slices.Clone(m)
		alter(&other[1])
		check(NewBook("network", "self", "profile", other), raw, refs, now, 0, 1)
	}
	for _, resolved := range []map[string]string{nil, {"destination": "peer1", "trusted": "lane1", "second": "lane1"}, {"destination": "peer1", "trusted": "trusted", "second": "lane2"}} {
		check(b, raw, resolved, now, 0, 1)
	}
	for _, foreign := range []*Book{NewBook("changed", "self", "profile", m), NewBook("network", "other", "profile", m), NewBook("network", "self", "different", m), nil} {
		if _, e := foreign.List(raw, refs, now); e == nil {
			t.Fatal("scope drift accepted")
		}
	}
	if _, e := b.Save(raw, s, "destination", now.Add(5*time.Second)); e == nil {
		t.Fatal("stale snapshot")
	}
	if _, e := b.Save(raw, s, "unknown", now); e == nil {
		t.Fatal("unverified peer")
	}
	if _, e := b.List(raw, refs, now.Add(-time.Second)); e == nil {
		t.Fatal("future record")
	}
	for _, bad := range [][]byte{{}, append(bytes.Clone(raw), ' '), bytes.Replace(raw, []byte("auto"), []byte("off"), 1), bytes.Replace(raw, []byte("{"), []byte(`{"version":1,`), 1), bytes.Repeat([]byte("x"), PresetLimit+1)} {
		if _, e := b.List(bad, refs, now); e == nil {
			t.Fatal("bad file issued a preset")
		}
		if _, e := b.Save(bad, s, "destination", now); e == nil {
			t.Fatal("bad file overwritten")
		}
	}
	empty, e := b.Empty()
	if e != nil {
		t.Fatal(e)
	}
	check(b, empty, refs, now, 0, 0)
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			got, err := b.Save(raw, s, "destination", now)
			if err != nil || !bytes.Equal(got, raw) {
				t.Error("non-idempotent draft")
			}
		})
	}
	wg.Wait()
}

func TestPresetCapacityAndExpiration(t *testing.T) {
	m, refs := presetInputs()
	var peers []string
	for i := range MaxPeers + 1 {
		name := fmt.Sprintf("member-%d", i)
		m = append(m, Member{Node: name, IP: netip.AddrFrom4([4]byte{100, 64, 1, byte(i + 1)}), Key: "public-" + name, Name: name, Online: true})
		peers = append(peers, name)
		refs[name] = "ref-" + name
	}
	b := NewBook("network", "self", "profile", m)
	var raw []byte
	s := fixture()
	now := time.Unix(s.Paths[0].Updated, 0)
	for _, peer := range peers[:MaxPeers] {
		s.Paths[0].Peer = peer
		var e error
		raw, e = b.Save(raw, s, peer, now)
		if e != nil {
			t.Fatal(e)
		}
	}
	s.Paths[0].Peer = peers[MaxPeers]
	if _, e := b.Save(raw, s, peers[MaxPeers], now); e == nil {
		t.Fatal("unexpected eviction")
	}
	now = now.Add(PresetLifetime)
	s.Paths[0].Updated = now.Unix()
	next, e := b.Save(raw, s, peers[MaxPeers], now)
	if e != nil {
		t.Fatal(e)
	}
	if v, e := b.List(next, refs, now); e != nil || len(v.Items) != 1 || v.Hidden != 0 {
		t.Fatal("expired drafts not pruned")
	}
}
func TestCompareOnlyCurrentAndComparableProbeWindows(t *testing.T) {
	build := func() Path {
		p := fixture().Paths[0]
		p.Mode, p.Reason = "auto", "relaying"
		p.Progress = &Progress{Eligible: 1}
		p.Direct = measured(10, 9, 107, 13)
		p.Relays[0].Quality = measured(10, 10, 72, 3)
		return p
	}
	p := build()
	now := time.Unix(p.Updated, 0)
	d := p.difference(now)
	if d == nil || d.RTT != -35 || d.Loss != -10 || d.Jitter != -10 || d.Rounds != 10 || !strings.Contains(d.Summary(), "-10.0 个百分点") {
		t.Fatal("bad comparison", d)
	}
	if p.difference(now.Add(5*time.Second)) != nil || p.difference(now.Add(-time.Second)) != nil {
		t.Fatal("stale comparison")
	}
	p.Direct = measured(10, 10, 71.95, 3)
	if !strings.Contains(p.difference(now).Summary(), "增加不足 0.1") {
		t.Fatal("tiny delta rounded to zero")
	}
	for _, change := range []func(*Path){
		func(p *Path) { p.Mode = "manual" }, func(p *Path) { p.Relay = "" }, func(p *Path) { p.Progress = nil }, func(p *Path) { p.Direct.Jitter = nil },
		func(p *Path) { p.Direct = measured(9, 9, 30, 5) }, func(p *Path) { p.Direct = measured(10, 0, 0, 0) },
		func(p *Path) { p.Relays[0].State = "probing" }, func(p *Path) { p.Direct = measured(10, 9, math.NaN(), 1) },
		func(p *Path) { p.Direct = measured(5, 5, 40, 4); p.Relays[0].Quality = p.Direct },
	} {
		q := build()
		change(&q)
		if q.difference(time.Unix(q.Updated, 0)) != nil {
			t.Fatal("incomparable windows used")
		}
	}
	s := Snapshot{Self: "self", Paths: []Path{build()}}
	_, refs := presetInputs()
	v, ok := s.Refs(refs)
	if !ok || len(v) != 1 || v[0].Delta == nil {
		t.Fatal("comparison not projected")
	}
	raw, e := json.Marshal(s)
	if e != nil || bytes.Contains(raw, []byte("delta")) {
		t.Fatal("local comparison escaped to API")
	}
}
