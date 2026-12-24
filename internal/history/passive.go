package history

import (
	"slices"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// PassiveStats always describes one receiver's view of one peer. Never
// attribute a missing position to a transport path or an application.
type PassiveStats struct {
	Intervals   int           `json:"intervals"`
	Positions   uint64        `json:"positions"`
	Missing     uint64        `json:"missing"`
	LossPercent *float64      `json:"loss_percent"`
	Paths       []PathLatency `json:"paths"`
	Limited     bool          `json:"limited"`
}

type passivePath struct {
	values       []uint32
	diffs, pairs uint64
}

type passiveSummary struct {
	stats PassiveStats
	paths map[protocol.PathType]*passivePath
}

func (s *passiveSummary) add(p *protocol.PassiveInterval, since int64) {
	if p == nil || p.SinceNS != since || !p.Valid() {
		return
	}
	s.stats.Intervals++
	s.stats.Positions += uint64(p.Positions)
	s.stats.Missing += uint64(p.Missing)
	s.stats.Limited = s.stats.Limited || p.Limited
	if len(p.RTTUS) == 0 {
		return
	}
	if s.paths == nil {
		s.paths = make(map[protocol.PathType]*passivePath)
	}
	g := s.paths[p.Path]
	if g == nil {
		g = new(passivePath)
		s.paths[p.Path] = g
	}
	g.values = append(g.values, p.RTTUS...)
	// Do not bridge an unknown address, an idle gap or a change of path
	// between two capture windows. Only neighbors in a proven run count.
	for i := 1; i < len(p.RTTUS); i++ {
		a, b := p.RTTUS[i-1], p.RTTUS[i]
		g.diffs += uint64(max(a, b) - min(a, b))
		g.pairs++
	}
}

func (s *passiveSummary) finish() *PassiveStats {
	if s.stats.Intervals == 0 {
		return nil
	}
	r := s.stats
	if r.Positions != 0 {
		p := 100 * float64(r.Missing) / float64(r.Positions)
		r.LossPercent = &p
	}
	r.Paths = []PathLatency{}
	for _, path := range protocol.CorePaths() {
		g := s.paths[path]
		if g == nil {
			continue
		}
		slices.Sort(g.values)
		rank := func(f int) float64 { return float64(g.values[(len(g.values)*f-1)/100]) / 1000 }
		l := PathLatency{Path: path, Count: len(g.values), P50: rank(50), P95: rank(95), P99: rank(99)}
		if g.pairs > 0 {
			v := float64(g.diffs) / float64(g.pairs) / 1000
			l.Jitter = &v
		}
		r.Paths = append(r.Paths, l)
	}
	return &r
}

// LatestPassive is shared with the desktop. Callers verify the same lifetime,
// peer, generation, counter continuity and monotonic boundaries first.
func LatestPassive(p *protocol.PassiveInterval, since int64) *PassiveStats {
	var s passiveSummary
	s.add(p, since)
	return s.finish()
}
