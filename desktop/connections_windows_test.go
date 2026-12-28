package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/types/key"
)

// Counter tests use independent views. The tray history has its own lifetime.
func linkView(s controlState, prev *linkBaseline) (*ConnectionView, *linkBaseline) {
	return new(linkHistory).collect(s, prev, true)
}

func connectionFixture(now time.Time) controlState {
	st := &ipnstate.Status{BackendState: "Running", HaveNodeKey: true, Self: &ipnstate.PeerStatus{ID: "internal-self"},
		Peer: map[key.NodePublic]*ipnstate.PeerStatus{
			key.NewNode().Public(): {ID: "internal-id", Active: true, Online: true, DNSName: "Camera.secret-tailnet.test.", CurAddr: "192.0.2.15:4321", LastHandshake: now.Add(-time.Minute), LastWrite: now.Add(-time.Second)},
			key.NewNode().Public(): {ID: "offline", HostName: "last-laptop", LastWrite: now.Add(-3 * time.Minute), Relay: "private-derp", CurAddr: "192.0.2.16:4321"},
			key.NewNode().Public(): {ID: "silent", Online: true, HostName: "unrelated", Relay: "hidden", LastWrite: now.Add(time.Hour)},
			key.NewNode().Public(): {ID: "expired", Expired: true, Active: true, HostName: "expired-peer"},
			key.NewNode().Public(): {ID: "active-bad-name", Active: true, HostName: "bad-display@private", Relay: "private-derp"},
		}}
	sample := statusLinks(st, summarize(st, now), now)
	p := protocol.CorePeer{Generation: 2, Selected: protocol.PathTypeDERP, Paths: make(map[protocol.PathType]protocol.PathCounters)}
	for _, path := range protocol.CorePaths() {
		p.Paths[path] = protocol.PathCounters{TxBytes: 112, RxBytes: 88}
	}
	sample.frame = full.Frame{Self: "internal-self", Source: "mc-" + strings.Repeat("2", 32), Revision: ingest.WindowsFullRevision, Peers: map[string]protocol.CorePeer{"internal-id": p}}
	return controlState{state: "Running", node: "internal-self", profile: "internal-profile", user: "this-user", links: sample}
}

func findRow(t *testing.T, v *ConnectionView, name string) ConnectionRow {
	t.Helper()
	for _, row := range v.Rows {
		if row.Name == name {
			return row
		}
	}
	t.Fatal("missing expected projection")
	return ConnectionRow{}
}

func TestDirectoryActivityMatchesVerifiedConnection(t *testing.T) {
	s := connectionFixture(time.Now())
	_, baseline := linkView(s, nil)
	devices := []deviceLine{
		{id: "internal-self", name: "self", state: "本机"},
		{id: "silent", name: "studio", state: "在线"},
		{id: "internal-id", name: "studio", state: "在线"},
		{id: "expired", name: "office", state: "密钥过期"},
		{id: "active-bad-name", name: "未命名设备", state: "离线"},
	}
	view := directoryConnections(devices, s.links.links, baseline.peers)
	if devices[2].activePath != "" || view[2].activityLabel() != "活跃 · DERP 中继" || view[4].activityLabel() != "活跃 · 路径未确认" || view[4].state != "离线" {
		t.Fatal("wrong active path, mutated input or confused presence")
	}
	for _, i := range []int{0, 1, 3} {
		if view[i].activityLabel() != "" {
			t.Fatal("inferred activity for local, idle or expired peer")
		}
	}
	d := &deviceDirectory{devices: view, filter: slices.Index(deviceFilters[:], "活跃")}
	if !slices.Equal(d.filterRows(""), []int{2, 4}) || !slices.Equal(d.filterRows("DeRp"), []int{2}) ||
		!slices.Equal(d.filterRows("STUDIO"), []int{2}) || len(d.filterRows("直连")) != 0 {
		t.Fatal("active filter confused names or guessed a path")
	}
	peer := baseline.peers["internal-id"]
	peer.RelayName = "lab/1a"
	baseline.peers["internal-id"] = peer
	view = directoryConnections(view, s.links.links, baseline.peers)
	d.devices = view
	if view[2].activityLabel() != "活跃 · DERP 中继 · lab/1a" || view[1].relayName != "" || !slices.Equal(d.filterRows("LAB/1A"), []int{2}) {
		t.Fatal("relay unavailable or joined by display name")
	}
	// A lost core snapshot discards previous evidence. Only an independently
	// observed endpoint can still establish the selected path.
	next := directoryConnections(view, s.links.links, nil)
	if next[2].activityLabel() != "活跃 · IPv4 直连" || next[2].relayName != "" || view[2].activePath != protocol.PathTypeDERP {
		t.Fatal("stale relay or changed previous frame")
	}
	for _, row := range directoryConnections(next, nil, baseline.peers) {
		if row.activePath != "" {
			t.Fatal("retained activity without current local evidence")
		}
	}
}

func TestPassiveLinkViewRequiresSameVerifiedPeer(t *testing.T) {
	now := time.Now()
	sample := func(d time.Duration, n uint64) controlState {
		s := connectionFixture(now.Add(d))
		s.links.frame.Quality = map[string]full.Reading{"internal-id": {
			Received: 99 * n, Missing: n, Pongs: 2 * n, Path: protocol.PathTypeDirectIPv6,
			RTTUS: []uint32{12980, 15980},
		}}
		return s
	}
	v, prev := linkView(sample(0, 1), nil)
	if findRow(t, v, "camera").Passive != nil {
		t.Fatal("the first local read is a baseline")
	}
	v, fresh := linkView(sample(30*time.Second, 2), prev)
	p := findRow(t, v, "camera").Passive
	if p == nil || p.Positions != 100 || p.Missing != 1 || p.LossPercent == nil || *p.LossPercent != 1 ||
		len(p.Paths) != 1 || p.Paths[0].Path != protocol.PathTypeDirectIPv6 || p.Paths[0].Jitter == nil || *p.Paths[0].Jitter != 3 {
		t.Fatalf("unexpected passive evidence: %+v", p)
	}
	b, err := json.Marshal(v)
	if err != nil || strings.Contains(string(b), "internal-id") || strings.Contains(string(b), "RTTUS") || strings.Contains(string(b), "rtt_us") {
		t.Fatal("private core data exposed")
	}
	for name, change := range map[string]func(*controlState){
		"account":  func(s *controlState) { s.profile += "2" },
		"restart":  func(s *controlState) { s.links.frame.Source = "mc-" + strings.Repeat("a", 32) },
		"old-core": func(s *controlState) { s.links.frame.Quality = nil },
		"gap":      func(s *controlState) { s.links.at = now.Add(90 * time.Second) },
		"idle":     func(s *controlState) { s.links.frame.Quality = fresh.quality },
		"replaced": func(s *controlState) {
			peer := s.links.frame.Peers["internal-id"]
			peer.Generation++
			s.links.frame.Peers["internal-id"] = peer
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := sample(60*time.Second, 3)
			change(&s)
			v, _ := linkView(s, fresh)
			if findRow(t, v, "camera").Passive != nil {
				t.Fatal("attributed an unverified interval")
			}
		})
	}
}

func TestLinkViewUsesActualCountersAndNoAddressBook(t *testing.T) {
	now := time.Now()
	s := connectionFixture(now)
	view, prior := linkView(s, nil)
	if len(view.Rows) != 3 || !view.Measured || view.Seconds != 0 || view.paths.DERP != 1 || view.paths.Direct4 != 0 || s.links.network.Paths.Direct4 != 1 || s.links.network.Paths.DERP != 0 {
		t.Fatal("incoherent point counts")
	}
	b, _ := json.Marshal(view)
	for _, private := range []string{"private", "internal", "secret-tailnet", "192.0.2", "expired-peer", "unrelated", "bad-display", "mc-", "this-user"} {
		if strings.Contains(string(b), private) {
			t.Error("unexpected local detail")
		}
	}
	r := findRow(t, view, "camera")
	if r.Path != protocol.PathTypeDERP || !r.Online || !r.Active || r.Delta != nil || r.Bytes == nil || *r.Bytes != (LinkBytes{448, 352}) {
		t.Fatal("wrong baseline")
	}
	if r := findRow(t, view, "last-laptop"); r.Active || r.Online || r.Path != protocol.PathTypeUnknown {
		t.Fatal("stale endpoint presented as active")
	}
	if findRow(t, view, "").Path != protocol.PathTypeUnknown {
		t.Fatal("configured DERP turned into evidence")
	}
	s = connectionFixture(now.Add(30 * time.Second))
	peer := s.links.frame.Peers["internal-id"]
	peer.Paths[protocol.PathTypeDirectIPv4] = protocol.PathCounters{TxBytes: 190, RxBytes: 88}
	peer.Paths[protocol.PathTypeDERP] = protocol.PathCounters{TxBytes: 112, RxBytes: 109}
	next, _ := linkView(s, prior)
	r = findRow(t, next, "camera")
	if next.Seconds != 30 || !moving(r) || *r.Delta != (LinkBytes{78, 21}) || len(r.Transfers) != 2 || r.Transfers[1].Path != protocol.PathTypeDERP {
		t.Fatal("missing path breakdown")
	}
}

func TestIntervalBeyondDisplayLimit(t *testing.T) {
	now := time.Now()
	snapshot := func(at time.Time, n uint64) controlState {
		s := connectionFixture(at)
		s.links.links = nil
		s.links.frame.Peers = make(map[string]protocol.CorePeer)
		const size = 131
		s.links.network = Network{State: "Running", Peers: new(int(size)), Active: new(0), Expired: new(0), Paths: &Paths{}}
		for i := range size {
			id := fmt.Sprintf("device-%03d", i)
			p := protocol.CorePeer{Generation: 4, Selected: protocol.PathTypeUnknown, Paths: make(map[protocol.PathType]protocol.PathCounters)}
			for _, path := range protocol.CorePaths() {
				p.Paths[path] = protocol.PathCounters{}
			}
			p.Paths[protocol.PathTypeDirectIPv4] = protocol.PathCounters{TxBytes: n * 120, TxPackets: n}
			p.Paths[protocol.PathTypeDERP] = protocol.PathCounters{RxBytes: n * 490, RxPackets: n * 3}
			s.links.frame.Peers[id] = p
			s.links.links = append(s.links.links, observedLink{id, ConnectionRow{Name: id, Path: protocol.PathTypeUnknown, LastSend: &at}})
		}
		return s
	}
	first, prior := linkView(snapshot(now, 7), nil)
	if first.Unlisted != nil || first.Seconds != 0 {
		t.Fatal("first sample cannot supply an interval")
	}
	current := snapshot(now.Add(17*time.Second), 8)
	v, _ := linkView(current, prior)
	if len(v.Rows) != 128 || v.More != 3 || v.Seconds != 17 || v.Unlisted == nil || v.Unlisted.Peers != 3 ||
		v.Unlisted.Bytes == nil || *v.Unlisted.Bytes != (LinkBytes{360, 1470}) ||
		v.Unlisted.Packets == nil || *v.Unlisted.Packets != (LinkPackets{3, 9}) {
		t.Fatal("missing or double-counted traffic beyond the display limit")
	}
	b, err := json.Marshal(v)
	if err != nil || strings.Contains(string(b), "device-128") || strings.Contains(string(b), "device-130") {
		t.Fatal("unlisted peer labels must remain private")
	}
	current.profile = "another-profile"
	changed, _ := linkView(current, prior)
	if changed.Unlisted != nil || changed.Seconds != 0 {
		t.Fatal("previous account's interval survived a profile change")
	}
}

func TestUnlistedTrafficSeparatesZeroMissingAndOverflow(t *testing.T) {
	var missing observedLink
	zero := observedLink{row: ConnectionRow{Delta: &LinkBytes{}, Packets: &LinkPackets{}}}
	if sum := unlistedTraffic([]observedLink{missing}); sum.Peers != 0 || sum.Bytes != nil || sum.Packets != nil {
		t.Fatal("missing counters presented as zero")
	}
	if sum := unlistedTraffic([]observedLink{missing, zero}); sum.Peers != 1 || sum.Bytes == nil || sum.Packets == nil || moving(zero.row) {
		t.Fatal("comparable idle interval lost")
	}
	one := observedLink{row: ConnectionRow{Delta: &LinkBytes{1, 2}}}
	if sum := unlistedTraffic([]observedLink{one, zero}); sum.Peers != 2 || sum.Packets != nil || sum.Bytes == nil || sum.Bytes.Sent != 1 {
		t.Fatal("incomplete packets must not mask byte counts")
	}
	onlyPackets := observedLink{row: ConnectionRow{Delta: &LinkBytes{}, Packets: &LinkPackets{1, 0}}}
	if !moving(onlyPackets.row) {
		t.Fatal("packet activity omitted")
	}
	big := observedLink{row: ConnectionRow{Delta: &LinkBytes{maxLinkValue, 0}, Packets: &LinkPackets{maxLinkValue, 0}}}
	if sum := unlistedTraffic([]observedLink{big, onlyPackets}); sum.Packets != nil || sum.Bytes == nil {
		t.Fatal("unsafe packet sum")
	}
	if sum := unlistedTraffic([]observedLink{big, one}); sum.Bytes != nil {
		t.Fatal("unsafe byte sum")
	}
}

func TestLinkViewRequiresContinuousEvidence(t *testing.T) {
	now := time.Now()
	_, prev := linkView(connectionFixture(now), nil)
	for _, cause := range []string{"node", "profile", "source", "counter", "generation", "missing", "overflow", "stale", "user", "time", "invalid"} {
		t.Run(cause, func(t *testing.T) {
			s := connectionFixture(now.Add(30 * time.Second))
			frame := &s.links.frame
			p := frame.Peers["internal-id"]
			switch cause {
			case "node":
				s.node = "another"
			case "profile":
				s.profile = "different"
			case "user":
				s.user = "another-user"
			case "source":
				frame.Source = "mc-" + strings.Repeat("a", 32)
			case "counter":
				p.Paths[protocol.PathTypeDERP] = protocol.PathCounters{TxBytes: 1, RxBytes: 9999}
			case "generation":
				p.Generation++
			case "missing":
				delete(p.Paths, protocol.PathTypeDERP)
			case "overflow":
				p.Paths[protocol.PathTypeDERP] = protocol.PathCounters{TxBytes: 1 << 60, RxBytes: 8}
			case "stale":
				s.links.at = now.Add(90 * time.Second)
			case "time":
				s.links.at = now
			case "invalid":
				frame.Revision = "unverified"
			}
			frame.Peers["internal-id"] = p
			v, _ := linkView(s, prev)
			r := findRow(t, v, "camera")
			if r.Delta != nil || r.Transfers != nil {
				t.Fatal("counter discontinuity bridged")
			}
			if cause == "invalid" || cause == "missing" || cause == "node" {
				if r.Path != protocol.PathTypeDirectIPv4 || r.Bytes != nil || v.Measured {
					t.Fatal("bad frame affected link")
				}
			}
		})
	}
}

func TestViewSlotTracksOnlyThisWindowsSession(t *testing.T) {
	now := time.Now()
	s := connectionFixture(now)
	for i := range s.links.links {
		s.links.links[i].row.Name = "same"
	}
	first, baseline := linkView(s, nil)
	if len(first.Rows) != 3 || first.Rows[0].Slot == first.Rows[1].Slot || len(first.Rows[0].Slot) != 16 {
		t.Fatal("same names share an expansion")
	}
	id := "internal-id"
	original := baseline.slots[id]
	if original == "" {
		t.Fatal("activity missing")
	}
	for _, tc := range []struct {
		change string
		same   bool
	}{
		{"same", true}, {"no-core", true}, {"different-profile", false}, {"different-user", false}, {"expired", false}, {"dropped", false},
	} {
		next := connectionFixture(now.Add(30 * time.Second))
		switch tc.change {
		case "no-core":
			next.links.frame = full.Frame{}
		case "different-profile":
			next.profile = "secondary"
		case "different-user":
			next.user = "other"
		case "expired":
			next.links.at = now.Add(76 * time.Second)
		case "dropped":
			next.links.links = nil
		}
		_, newView := linkView(next, baseline)
		if (newView.slots[id] == original) != tc.same || tc.change == "dropped" && len(newView.slots) != 0 {
			t.Fatal("unexpected row retention", tc.change)
		}
	}
}
func TestChangeHistoryAndPacketIncrements(t *testing.T) {
	at := time.Now().UTC()
	start := connectionFixture(at.Add(-30 * time.Second))
	_, previous := linkView(start, nil)
	s := connectionFixture(at)
	f := &s.links.frame
	p := f.Peers["internal-id"]
	a := p.Paths[protocol.PathTypeDirectIPv4]
	a.TxPackets = 71
	a.RxPackets = 42
	a.TxBytes += 6400
	a.RxBytes += 3200
	p.Paths[protocol.PathTypeDirectIPv4] = a
	for i := 0; i < 6; i++ {
		from, to := protocol.PathTypeDERP, protocol.PathTypeDirectIPv4
		if i%2 == 1 {
			from, to = to, from
		}
		f.Cursor++
		f.Events = append(f.Events, full.Change{Peer: "internal-id", Sequence: f.Cursor, At: at.Add(time.Duration(i-5) * time.Second), AgeNS: int64(time.Duration(5-i) * time.Second), Previous: from, Current: to})
	}
	prior := *s.links.network.Paths
	for range 2 {
		v, _ := linkView(s, previous)
		r := findRow(t, v, "camera")
		if len(r.Changes) != 3 || !r.Changes[0].At.Equal(at) || r.Changes[0].From != protocol.PathTypeDirectIPv4 || r.Changes[0].To != protocol.PathTypeDERP {
			t.Fatal("inaccurate path history")
		}
		if r.Packets == nil || r.Packets.Sent != 71 || r.Packets.Received != 42 || v.paths.DERP != 1 || v.paths.Direct4 != 0 || *s.links.network.Paths != prior {
			t.Fatal("snapshot mutation or bad packet delta")
		}
	}
	f.Events = []full.Change{
		{Initial: true, Peer: "internal-id", Sequence: 1, At: at, Previous: protocol.PathTypeUnknown, Current: protocol.PathTypeDERP},
		{Peer: "internal-id", Sequence: 2, At: at.Add(time.Hour), Previous: protocol.PathTypeDERP, Current: protocol.PathTypePeerRelay},
		{Peer: "internal-id", Sequence: 3, At: at.Add(-time.Hour), Previous: protocol.PathTypeDERP, Current: protocol.PathTypeDirectIPv6},
		{Peer: "internal-id", Sequence: 4, At: at, AgeNS: int64(time.Hour), Previous: protocol.PathTypeDERP, Current: protocol.PathTypeDirectIPv6},
	}
	a.TxPackets = 1 << 55
	p.Paths[protocol.PathTypeDirectIPv4] = a
	v, _ := linkView(s, previous)
	r := findRow(t, v, "camera")
	if len(r.Changes) != 0 || r.Packets != nil || !v.Measured || r.Delta == nil {
		t.Fatal("stale event or invalid packet value")
	}
	if safeShortName("TSKEY-synthetic") || safeShortName("test.invalid") {
		t.Fatal("unsafe display label")
	}
}

func TestPrivateCounterReadRechecksOwner(t *testing.T) {
	for _, tc := range []string{"ok", "switched", "denied", "mixed", "trailing"} {
		t.Run(tc, func(t *testing.T) {
			s := connectionFixture(time.Now())
			if tc == "mixed" {
				s.links.frame.Self = "another"
			}
			net := &full.CachedNetwork{At: time.Now().UTC(), UDP4: "reply", Regions4: 3, UDP6: "unknown", Mapping: "unchanged", UPnP: "unknown", PMP: "unseen", PCP: "detected"}
			record, err := json.Marshal(struct {
				full.Frame
				Network *full.CachedNetwork
			}{s.links.frame, net})
			if err != nil {
				t.Fatal(err)
			}
			s.links.frame = full.Frame{}
			auth := `{"ID":"internal-profile","LocalUserID":"this-user","NodeID":"internal-self"}`
			tr := localOnly{mockIPC(func(r *http.Request) (*http.Response, error) {
				switch r.Method + " " + r.URL.RequestURI() {
				case "GET /localapi/v0/observer/full":
					if r.Header.Get(full.PassiveHeader) != "1" || r.Header.Get(protocol.RelaysHeader) != "1" || r.Header.Get(full.NetworkHeader) != full.NetworkFormat {
						t.Fatal("missing passive read opt-in")
					}
					res := mockResponse(200, string(record))
					if tc == "denied" {
						res = mockResponse(403, "denied")
					} else if tc == "trailing" {
						res = mockResponse(200, string(record)+"{}")
					}
					res.Request = r
					return res, nil
				case "GET /localapi/v0/profiles/current":
					if tc == "switched" {
						auth = strings.ReplaceAll(auth, "this-user", "somebody-else")
					}
					return mockResponse(200, auth), nil
				}
				t.Fatal("unknown request")
				return nil, errControl
			})}
			api := localCore{Client: &local.Client{OmitAuth: true, UseSocketOnly: true, Transport: tr}}
			if ok := api.completeLinks(t.Context(), &s); ok != (tc != "switched") {
				t.Fatal("account gate")
			}
			if (s.links.frame.Source != "") != (tc == "ok") {
				t.Fatal("counter gate")
			}
			if (s.links.environment != nil) != (tc == "ok") || s.links.environment != nil && *s.links.environment != *net {
				t.Fatal("network check crossed the profile gate")
			}
		})
	}
}

func TestPickerCannotReportFalseCancellation(t *testing.T) {
	for _, response := range []string{"probe-picker", "probe-skipped", "probe-review"} {
		t.Run(response, func(t *testing.T) {
			d, f, _ := testDesktop(t, "Running", ipn.Prefs{WantRunning: true})
			f.state.peers = []exitChoice{{"peer", "sample"}}
			var stopped bool
			c := &monitorChild{owner: f.state, cancel: func() { stopped = true }}
			d.monitor = &desktopMonitor{child: c, status: MonitorView{State: "running", Registration: "approved"}}
			defer func() { d.monitor.child = nil }()
			d.actions.choose = func(_ context.Context, _ []exitChoice, action string) (int, error) {
				if action != "monitor-probe" {
					t.Fatal("wrong picker")
				}
				switch response {
				case "probe-picker":
					return -1, errControl
				case "probe-skipped":
					return -1, nil
				}
				return 0, nil
			}
			d.actions.confirm = func(context.Context, string) (bool, error) { return false, errControl }
			ctrl := d.preview(t.Context(), Network{State: "Running"})
			if !d.monitorView().CanProbe || slices.Contains(ctrl.Actions, "monitor-probe") {
				t.Fatal("wrong permissions")
			}
			if v := d.Control("monitor-probe", ctrl.Revision); v != response || stopped {
				t.Fatalf("got %s", v)
			}
		})
	}
}
