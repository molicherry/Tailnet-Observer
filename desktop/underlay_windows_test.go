package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/fullpath"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func underlaySequence(to protocol.PathType) []controlState {
	const v6 = protocol.PathTypeDirectIPv6
	base := time.Date(2026, 7, 1, 8, 0, 0, 0, time.UTC)
	var series []controlState
	for i := 0; i < 5; i++ {
		at := base.Add(time.Duration(i) * 15 * time.Second)
		check := &full.CachedNetwork{At: base.Add(-time.Minute), UDP4: "reply", UDP6: "reply", Regions4: 1, Regions6: 1, Mapping: "unknown", UPnP: "unknown", PMP: "unknown", PCP: "unknown"}
		path := v6
		var events []full.Change
		if i >= 2 {
			path = to
			check.UDP6, check.Regions6, check.At = "no-reply", 0, base.Add(23*time.Second)
			events = []full.Change{{At: base.Add(25 * time.Second), Sequence: 1, Previous: v6, Current: to}}
		}
		s := historySample(at, path, events...)
		s.links.environment = check
		s.transport = &fullpath.Snapshot{Self: string(s.node), Paths: []fullpath.Path{}}
		p := s.links.frame.Peers["internal-id"]
		sent := uint64(min(i, 1) + 1)
		p.Paths[v6] = protocol.PathCounters{TxBytes: sent * 700, TxPackets: sent}
		other := uint64(max(i-1, 0))
		p.Paths[to] = protocol.PathCounters{TxBytes: other * 600, TxPackets: other}
		series = append(series, s)
	}
	return series
}

func evidenceRows(t *testing.T, series []controlState, tray bool) *IPv6Evidence {
	t.Helper()
	var h linkHistory
	var baseline *linkBaseline
	var view *ConnectionView
	for i, s := range series {
		s.links.at = s.links.at.UTC()
		view, baseline = h.collect(s, baseline, !tray || i == len(series)-1)
		if i < 3 && view != nil && findRow(t, view, "camera").IPv6 != nil {
			t.Fatal("evidence before post-transition traffic")
		}
	}
	if view == nil {
		return nil
	}
	for _, row := range view.Rows {
		if row.Name == "camera" {
			return row.IPv6
		}
		if row.IPv6 != nil {
			t.Fatal("joined a different direction")
		}
	}
	return nil
}

func TestUnderlayEvidenceNeedsIndependentTransmitGrowth(t *testing.T) {
	for _, to := range []protocol.PathType{protocol.PathTypeDirectIPv4, protocol.PathTypePeerRelay, protocol.PathTypeDERP} {
		for _, tray := range []bool{true, false} {
			series := underlaySequence(to)
			result := evidenceRows(t, series, tray)
			if result == nil || !result.Reply.Equal(series[0].links.environment.At) ||
				!result.Start.Equal(series[0].links.at) || !result.Direct.Equal(series[1].links.at) ||
				!result.Switch.Equal(series[2].links.frame.Events[0].At) || !result.NoReply.Equal(series[2].links.environment.At) ||
				!result.Since.Equal(series[2].links.at) || !result.Confirmed.Equal(series[3].links.at) {
				t.Fatalf("%s tray=%v evidence missing or moved", to, tray)
			}
			raw, err := json.Marshal(result)
			if err != nil || strings.Contains(string(raw), "internal-") || strings.Contains(string(raw), "mc-") {
				t.Fatal("raw details in clue")
			}
			// The next check may arrive after the recorded switch.
			series[2].links.environment = series[1].links.environment
			if evidenceRows(t, series[:4], tray) == nil {
				t.Fatal("later STUN observation lost")
			}
		}
	}
}

func TestUnderlayRejectsAmbiguousAndStaleEvidence(t *testing.T) {
	const to, v6 = protocol.PathTypeDERP, protocol.PathTypeDirectIPv6
	for reason, change := range map[string]func([]controlState){
		"no-before": func(s []controlState) {
			s[1].links.frame.Peers["internal-id"].Paths[v6] = s[0].links.frame.Peers["internal-id"].Paths[v6]
		},
		"no-after": func(s []controlState) {
			s[3].links.frame.Peers["internal-id"].Paths[to] = s[2].links.frame.Peers["internal-id"].Paths[to]
		},
		"tx-backwards": func(s []controlState) { s[3].links.frame.Peers["internal-id"].Paths[v6] = protocol.PathCounters{} },
		"direct-counterevidence": func(s []controlState) {
			s[3].links.frame.Peers["internal-id"].Paths[v6] = protocol.PathCounters{TxPackets: 3, TxBytes: 2400}
		},
		"still-v6": func(s []controlState) { s[3].links.environment = s[0].links.environment },
		"new-reply": func(s []controlState) {
			n := s[3].links.environment
			n.UDP6, n.Regions6 = "reply", 1
			n.At = s[3].links.at
		},
		"not-attempted":   func(s []controlState) { s[3].links.environment.UDP6 = "unknown" },
		"new-report":      func(s []controlState) { s[3].links.environment.At = s[3].links.at },
		"missing":         func(s []controlState) { s[1].links.environment = nil },
		"prior-check-old": func(s []controlState) { s[1].links.environment.At = s[1].links.at.Add(-5 * time.Minute) },
		"contradiction":   func(s []controlState) { s[2].links.environment.At = s[1].links.at },
		"session":         func(s []controlState) { s[2].user = "next" },
		"source":          func(s []controlState) { s[2].links.frame.Source = "mc-" + strings.Repeat("3", 32) },
		"generation": func(s []controlState) {
			p := s[2].links.frame.Peers["internal-id"]
			p.Generation++
			s[2].links.frame.Peers["internal-id"] = p
		},
		"idle": func(s []controlState) {
			for i := range s[2].links.links {
				s[2].links.links[i].row.Active = false
			}
		},
		"offline": func(s []controlState) {
			for i := range s[3].links.links {
				s[3].links.links[i].row.Online = false
			}
		},
		"private": func(s []controlState) {
			p := s[2].links.frame.Peers["internal-id"]
			p.RelayName = "private/relay"
			s[2].links.frame.Peers["internal-id"] = p
		},
		"manual":        func(s []controlState) { s[1].transport.Paths = []fullpath.Path{{Peer: "internal-id", Mode: "manual"}} },
		"unverified":    func(s []controlState) { s[1].transport = nil },
		"missing-event": func(s []controlState) { s[2].links.frame.Events = nil },
		"gap":           func(s []controlState) { s[2].links.frame.Events[0].Sequence = 2; s[2].links.frame.Cursor = 2 },
		"dropped":       func(s []controlState) { s[2].links.frame.Dropped++ },
		"two-changes": func(s []controlState) {
			f := &s[2].links.frame
			f.Events[0].Current = protocol.PathTypeDirectIPv4
			f.Events = append(f.Events, full.Change{At: s[2].links.at, Sequence: 2, Peer: "internal-id", Previous: protocol.PathTypeDirectIPv4, Current: to})
			f.Cursor = 2
		},
		"wrong-family": func(s []controlState) { s[2].links.frame.Events[0].Previous = protocol.PathTypeDirectIPv4 },
		"wrong-clock":  func(s []controlState) { s[2].links.frame.Events[0].AgeNS = 0 },
		"reversed":     func(s []controlState) { s[3].links.at = s[1].links.at },
		"long-gap":     func(s []controlState) { s[3].links.at = s[2].links.at.Add(time.Minute) },
	} {
		t.Run(reason, func(t *testing.T) {
			s := underlaySequence(to)
			change(s)
			if evidenceRows(t, s[:4], true) != nil {
				t.Fatal("unsubstantiated association")
			}
		})
	}
	s := underlaySequence(to)
	switched := s[2].links.frame.Events[0].At
	s[4].links.at = switched.Add(65 * time.Second)
	s = append(s, underlaySequence(to)[4])
	s[5].links.at = switched.Add(2 * time.Minute)
	if evidenceRows(t, s, true) != nil {
		t.Fatal("re-reading cannot extend lifetime")
	}
}
