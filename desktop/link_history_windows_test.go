package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func historySample(now time.Time, selected protocol.PathType, events ...full.Change) controlState {
	s := connectionFixture(now)
	s.prefs.want = true
	f := &s.links.frame
	p := f.Peers["internal-id"]
	p.Selected = selected
	f.Peers["internal-id"] = p
	for _, e := range events {
		e.Peer = "internal-id"
		e.AgeNS = int64(now.Sub(e.At))
		f.Cursor = e.Sequence
		f.Events = append(f.Events, e)
	}
	return s
}

func TestHistoryUsesRelayAtObservationNotLatestName(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 20, 0, 0, time.UTC)
	const v4, derp, peer = protocol.PathTypeDirectIPv4, protocol.PathTypeDERP, protocol.PathTypePeerRelay
	s := historySample(now, derp,
		full.Change{Sequence: 1, At: now.Add(-20 * time.Second), Previous: derp, PreviousRelay: "lab/2a", Current: peer, CurrentRelay: "other-hop"},
		full.Change{Sequence: 2, At: now.Add(-18 * time.Second), Previous: peer, PreviousRelay: "other-hop", Current: v4},
		full.Change{Sequence: 3, At: now.Add(-10 * time.Second), Previous: v4, Current: derp})
	sample := s.links.frame.Peers["internal-id"]
	sample.RelayName = "lab/2b"
	s.links.frame.Peers["internal-id"] = sample
	v, _ := linkView(s, nil)
	r := findRow(t, v, "camera")
	if r.RelayName != "lab/2b" || len(r.Changes) != 3 || r.Changes[0].ToRelay != "" || r.Changes[2].FromRelay != "lab/2a" ||
		r.Changes[2].ToRelay != "other-hop" || len(r.Timeline) != 1 || r.Timeline[0].Switches != 3 ||
		!slices.Equal(r.Timeline[0].Relays, []string{"lab/2a", "other-hop", "", "", "lab/2b"}) {
		t.Fatalf("relay evidence misattributed: %+v", r)
	}
	var m LinkMinute
	m.add(string(v4), "invalid")
	for _, n := range []string{"1a", "1b", "1c", "1d", "1e", "1f", "1g", "1h", "1i"} {
		m.add(string(derp), n)
	}
	m.add("idle", "invalid")
	if !m.Truncated || len(m.States) != 8 || !slices.Equal(m.Relays, []string{"1c", "1d", "1e", "1f", "1g", "1h", "1i", ""}) {
		t.Fatal("relay labels drifted when trimming the minute")
	}
}

func TestDirectSelectionRequiresEvidence(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 20, 0, 0, time.UTC)
	const v4, v6 = protocol.PathTypeDirectIPv4, protocol.PathTypeDirectIPv6
	const relay, peer, unknown = protocol.PathTypeDERP, protocol.PathTypePeerRelay, protocol.PathTypeUnknown
	start := full.Change{Initial: true, Sequence: 1, At: now.Add(-2 * time.Minute), Previous: unknown, Current: relay}
	first := full.Change{Sequence: 2, At: now.Add(-time.Minute), Previous: relay, Current: v4}
	for _, tc := range []struct {
		name   string
		events []full.Change
		want   string
	}{
		{"starts direct", []full.Change{{Initial: true, Sequence: 1, At: now, Previous: unknown, Current: v4}}, "first"},
		{"starts on DERP", []full.Change{start, first}, "first"},
		{"relay chain", []full.Change{start, {Sequence: 2, At: now.Add(-time.Minute), Previous: relay, Current: peer},
			{Sequence: 3, At: now, Previous: peer, Current: v6}}, "first"},
		{"missing prefix", []full.Change{first}, ""},
		{"missing middle", []full.Change{start, {Sequence: 4, At: now, Previous: relay, Current: v4}}, ""},
		{"discontinuous chain", []full.Change{start, {Sequence: 2, At: now, Previous: peer, Current: v6}}, ""},
		{"address family", []full.Change{start, first, {Sequence: 3, At: now, Previous: v4, Current: v6}}, ""},
		{"dropped", []full.Change{start, first}, ""},
		{"prior direct known", []full.Change{{Sequence: 99, At: now.Add(-time.Minute), Previous: v6, Current: peer},
			{Sequence: 100, At: now, Previous: peer, Current: v4}}, "restored"},
		{"direct then unknown and DERP", []full.Change{start, first,
			{Sequence: 3, At: now.Add(-4 * time.Second), Previous: v4, Current: unknown},
			{Sequence: 4, At: now.Add(-3 * time.Second), Previous: unknown, Current: relay},
			{Sequence: 5, At: now, Previous: relay, Current: v4}}, "restored"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := historySample(now, tc.events[len(tc.events)-1].Current, tc.events...)
			if tc.name == "dropped" {
				s.links.frame.Dropped = 1
			}
			v, _ := linkView(s, nil)
			row := findRow(t, v, "camera")
			if len(row.Changes) == 0 || row.Changes[0].Direct != tc.want {
				t.Fatalf("classification %q missing or incorrect: %+v", tc.want, row.Changes)
			}
		})
	}
}

func TestTimelineKeepsSubMinuteChangesAcrossRingReads(t *testing.T) {
	const direct, derp = protocol.PathTypeDirectIPv4, protocol.PathTypeDERP
	now := time.Date(2026, 1, 1, 0, 20, 0, 0, time.UTC)
	events := []full.Change{{Sequence: 1, At: now.Add(-35 * time.Second), Initial: true, Previous: protocol.PathTypeUnknown, Current: derp}}
	for i := 0; i < 5; i++ {
		from, to := derp, direct
		if i%2 == 1 {
			from, to = to, from
		}
		events = append(events, full.Change{Sequence: uint64(i + 2), At: now.Add(time.Duration(i-5) * time.Second), Previous: from, Current: to})
	}
	var h linkHistory
	// Capture the first choice while hidden, then let the ring overwrite it.
	h.collect(historySample(now.Add(-30*time.Second), derp, events[0]), nil, false)
	s := historySample(now, direct, events[1:]...)
	for range 3 {
		v, _ := h.collect(s, nil, true)
		row := findRow(t, v, "camera")
		if len(row.Timeline) != 1 || len(row.Changes) != 3 || row.Changes[0].Direct != "restored" ||
			h.peers["internal-id"].selections[1].Direct != "first" {
			t.Fatal("incorrect replay or event count")
		}
		m := row.Timeline[0]
		if m.Ago != 0 || m.Switches != 5 || m.Truncated ||
			!slices.Equal(m.States, []string{"derp", "direct_ipv4", "derp", "direct_ipv4", "derp", "direct_ipv4"}) {
			t.Fatalf("lost or duplicate fast transitions: %+v", m)
		}
	}
	// No extrapolation into the two minutes with no sampler or events.
	next := historySample(now.Add(3*time.Minute), derp)
	next.links.frame.Cursor = 106
	v, _ := h.collect(next, nil, true)
	row := findRow(t, v, "camera")
	if len(row.Timeline) != 2 || row.Timeline[1].Ago != 3 || row.Timeline[1].Switches != 5 ||
		row.Path != derp || len(row.Changes) != 3 || row.Changes[0].To != direct {
		t.Fatalf("overwritten ring affected current path or gaps: %+v", row.Timeline)
	}
	last := historySample(now.Add(linkWindow+time.Second), direct)
	last.links.frame.Cursor = 106
	v, _ = h.collect(last, nil, true)
	row = findRow(t, v, "camera")
	if len(row.Changes) != 0 || len(row.Timeline) != 2 || row.Timeline[1].Switches != 0 {
		t.Fatal("expired observations persisted")
	}
}

func TestLateFirstSelectionDoesNotRecoverItself(t *testing.T) {
	const direct, relay = protocol.PathTypeDirectIPv4, protocol.PathTypeDERP
	now := time.Now().UTC()
	initial := full.Change{Sequence: 1, Initial: true, Previous: protocol.PathTypeUnknown, Current: relay, At: now.Add(-time.Second)}
	for _, offset := range []time.Duration{-time.Millisecond, 0, time.Millisecond} {
		var h linkHistory
		h.collect(historySample(now, direct, initial), nil, false)
		e := full.Change{Sequence: 2, Previous: relay, Current: direct, At: now.Add(offset)}
		v, _ := h.collect(historySample(now.Add(30*time.Second), direct, initial, e), nil, true)
		change := findRow(t, v, "camera").Changes[0]
		if offset <= 0 && change.Direct != "first" || offset > 0 && change.Direct != "restored" {
			t.Fatalf("unexpected classification at relative offset %s: %q", offset, change.Direct)
		}
	}
}

func TestTrayReopenReusesOnlyVerifiedHistory(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 20, 0, 0, time.UTC)
	const direct, relay = protocol.PathTypeDirectIPv4, protocol.PathTypeDERP
	s := historySample(start, direct)
	d := &Desktop{actions: &localActions{read: func(context.Context) (controlState, controlAPI, error) {
		return s, nil, nil
	}}}
	view, baseline := d.trail.collect(s, nil, true)
	d.previous = baseline
	key := findRow(t, view, "camera").Slot
	for i := 1; i < 30; i++ {
		s = historySample(start.Add(time.Duration(i)*30*time.Second), relay)
		if i == 5 {
			for j, link := range s.links.links {
				if link.id == "internal-id" {
					s.links.links[j].row.Online = false
				}
			}
		}
		if d.refreshTray(t.Context(), d.tray.Load()) == nil || d.previous != baseline {
			t.Fatal("missed a tray read or advanced the traffic sampling window")
		}
	}
	now := start.Add(linkWindow)
	s = historySample(now, direct, full.Change{Sequence: 12, At: now.Add(-5 * time.Second), Previous: relay, Current: direct})
	s.links.frame.Peers["internal-id"].Paths[direct] = protocol.PathCounters{TxBytes: 512, RxBytes: 128, TxPackets: 8}
	v, _ := d.trail.collect(s, baseline, true)
	row := findRow(t, v, "camera")
	if len(row.Timeline) != 15 || row.Slot == key || v.Seconds != 30 || row.Delta == nil ||
		row.Delta.Sent != 400 || row.Delta.Received != 40 || row.Packets == nil || row.Packets.Sent != 8 || d.trail.tray != nil ||
		len(row.Changes) != 1 || row.Changes[0].Direct != "restored" ||
		len(row.Presence) != 2 || !row.Presence[0].Online || row.Presence[1].Online {
		t.Fatal("tray history, rate baseline or handles crossed their lifetime")
	}
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"internal-id", "internal-self", "this-user", "internal-profile", "192.0.", "secret-tailnet", "mc-", "cursor", "generation"} {
		if strings.Contains(string(data), secret) {
			t.Fatal("private marker leaked into UI")
		}
	}
	d.actions.read = func(context.Context) (controlState, controlAPI, error) { return controlState{}, nil, errControl }
	if d.refreshTray(t.Context(), d.tray.Load()) != nil || len(d.trail.peers) != 0 {
		t.Fatal("failed identity verification retained history")
	}
}

func TestTrayBaselineRequiresFreshCountersAndNeverReplacesLiveWindow(t *testing.T) {
	start := time.Now().UTC()
	sample := func(elapsed time.Duration, n uint64) controlState {
		s := historySample(start.Add(elapsed), protocol.PathTypeDirectIPv6)
		s.links.frame.Quality = map[string]full.Reading{"internal-id": {
			Received: 99 * n, Missing: n, Pongs: 2 * n, Path: protocol.PathTypeDirectIPv6, RTTUS: []uint32{21_000, 24_000},
		}}
		return s
	}
	for _, tc := range []struct {
		name string
		gap  time.Duration
	}{
		{"warm", 30 * time.Second}, {"too-quick", time.Second - 1}, {"stale", linkFresh + 1}, {"window", 30 * time.Second},
		{"reset", 30 * time.Second}, {"user", 30 * time.Second}, {"generation", 30 * time.Second}, {"source", 30 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var h linkHistory
			var prev *linkBaseline
			if tc.name == "window" {
				_, prev = h.collect(sample(-15*time.Second, 1), nil, true)
			}
			h.collect(sample(0, 2), nil, false)
			s := sample(tc.gap, 3)
			switch tc.name {
			case "user":
				s.user = "other"
			case "generation":
				p := s.links.frame.Peers["internal-id"]
				p.Generation++
				s.links.frame.Peers["internal-id"] = p
			case "source":
				s.links.frame.Source = "mc-" + strings.Repeat("a", 32)
			case "reset":
				s.links.frame.Peers["internal-id"].Paths[protocol.PathTypeDERP] = protocol.PathCounters{}
			}
			v, _ := h.collect(s, prev, true)
			row := findRow(t, v, "camera")
			switch tc.name {
			case "warm":
				if v.Seconds != 30 || row.Passive == nil || row.Passive.Positions != 100 || row.Passive.Missing != 1 {
					t.Fatal("missing verified tray comparison")
				}
			case "window":
				if v.Seconds != 45 || row.Passive == nil || row.Passive.Positions != 200 || row.Slot != prev.slots["internal-id"] {
					t.Fatal("tray changed a live window's sampling interval or handle")
				}
			default:
				if row.Delta != nil || row.Packets != nil || row.Passive != nil {
					t.Fatal("invalid interval was used")
				}
			}
		})
	}
}

func TestHistoryIsolatedOnBoundary(t *testing.T) {
	now := time.Now().UTC()
	for _, cause := range []string{"user", "profile", "node", "source", "generation", "lost", "unverified", "backward", "cursor", "removed", "expired"} {
		t.Run(cause, func(t *testing.T) {
			var h linkHistory
			a := historySample(now, protocol.PathTypeDirectIPv6)
			a.links.frame.Cursor = 3
			h.collect(a, nil, false)
			s := historySample(now.Add(2*time.Minute), protocol.PathTypeDERP)
			f := &s.links.frame
			f.Cursor = 4
			switch cause {
			case "profile":
				s.profile = "other"
			case "user":
				s.user = "other"
			case "node":
				s.node, f.Self = "another", "another"
			case "source":
				f.Source = "mc-" + strings.Repeat("e", 32)
			case "generation":
				p := f.Peers["internal-id"]
				p.Generation++
				f.Peers["internal-id"] = p
			case "lost":
				h.collect(controlState{}, nil, false)
			case "unverified":
				s.links.frame = full.Frame{}
			case "backward":
				s.links.at = now.Add(-time.Minute)
			case "cursor":
				f.Cursor = 1
			case "removed":
				missing := a
				missing.links.links = nil
				h.collect(missing, nil, false)
			case "expired":
				s.links.at = now.Add(linkWindow + time.Nanosecond)
			}
			v, _ := h.collect(s, nil, true)
			r := findRow(t, v, "camera")
			if len(r.Timeline) != 1 || len(r.Timeline[0].States) != 1 || len(r.Presence) != 0 ||
				cause != "unverified" && !h.peers["internal-id"].firstSample.IsZero() {
				t.Fatal("previous history visible after boundary")
			}
		})
	}
}

func TestHistoryBoundsAndClipping(t *testing.T) {
	const direct, relay = protocol.PathTypeDirectIPv4, protocol.PathTypeDERP
	var h linkHistory
	now := time.Now().UTC()
	for i := 0; i <= 200; i++ {
		at := now.Add(time.Duration(i) * time.Second)
		from, to := direct, relay
		if i%2 == 1 {
			from, to = to, from
		}
		s := historySample(at, to, full.Change{Sequence: uint64(i + 1), At: at, Previous: from, Current: to})
		for j := range s.links.links {
			s.links.links[j].row.Online = i%2 == 0
		}
		h.collect(s, nil, false)
	}
	p := h.peers["internal-id"]
	if len(p.selections) != ingest.MaxCoreChanges || len(p.presence) != 12 || len(p.samples) > 15 {
		t.Fatal("unbounded native history")
	}
	var row ConnectionRow
	p.render(h.at, &row)
	if len(row.Timeline[0].States) != 8 || !row.Timeline[0].Truncated || row.Timeline[0].Switches != 60 {
		t.Fatal("minute switch totals or truncation flag missing")
	}
}

func TestTrayReadDoesNotOverwriteNewerForeground(t *testing.T) {
	read, release := make(chan struct{}), make(chan struct{})
	now := time.Now().UTC()
	d := &Desktop{ctx: t.Context(), actions: &localActions{read: func(ctx context.Context) (controlState, controlAPI, error) {
		close(read)
		select {
		case <-release:
			return historySample(now, protocol.PathTypeDirectIPv6), nil, nil
		case <-ctx.Done():
			return controlState{}, nil, ctx.Err()
		}
	}}}
	done := make(chan *trayView, 1)
	go func() { done <- d.refreshTray(t.Context(), nil) }()
	<-read
	_, finish, err := d.begin(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	s := historySample(now.Add(time.Second), protocol.PathTypeDERP)
	s.profile = "new-user"
	d.trail.collect(s, nil, true)
	finish()
	close(release)
	if <-done != nil || d.trail.owner.profile != s.profile || !d.trail.peers["internal-id"].firstSample.IsZero() {
		t.Fatal("an old in-flight tray read replaced a newer profile")
	}
}
