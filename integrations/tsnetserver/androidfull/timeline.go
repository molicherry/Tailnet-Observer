package androidfull

import (
	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"slices"
	"time"
)

const timelineWindow = 15 * time.Minute

// Minute cells contain only selected paths or actual activity observations.
// There is no interpolation across the gaps between background samples.
type Minute struct {
	At          int64
	Path, Relay string
	Switches    int
}
type Point struct {
	At                int64
	Loss, RTT, Jitter *float64
	Path              protocol.PathType
}
type trace struct {
	generation, cursor, drops uint64
	started, direct           bool
	lastChoice                protocol.PathType
	at, firstSample           time.Time
	cells                     []Minute
	changes                   []Change
	points                    []Point
}

func directPath(p protocol.PathType) bool {
	return p == protocol.PathTypeDirectIPv4 || p == protocol.PathTypeDirectIPv6
}
func (t *trace) cell(at time.Time, path, relay string, event bool) {
	n := at.Truncate(time.Minute).UnixMilli()
	for i := range t.cells {
		v := &t.cells[i]
		if v.At == n {
			if event {
				v.Switches++
			}
			if path != v.Path || relay != v.Relay {
				if v.Path == "unknown" || v.Path == "idle" {
					v.Path, v.Relay = path, relay
				} else if path != "unknown" && path != "idle" {
					v.Path = "mixed"
					v.Relay = ""
				}
			}
			return
		}
	}
	m := Minute{At: n, Path: path, Relay: relay}
	if event {
		m.Switches = 1
	}
	t.cells = append(t.cells, m)
}
func (t *trace) event(e full.Change, now time.Time, reliable bool) {
	if e.At.After(now) || e.At.Before(t.at) || e.AgeNS < 0 || (now.Sub(e.At) >= timelineWindow) != (time.Duration(e.AgeNS) >= timelineWindow) {
		t.started = false
		return
	}
	if e.Initial {
		t.started = reliable && t.at.IsZero()
	} else if t.lastChoice != e.Previous {
		t.started = false
	}
	if directPath(e.Previous) {
		t.direct = true
	}
	value := Change{At: e.At.UnixMilli(), From: e.Previous, To: e.Current, PreviousRelay: e.PreviousRelay, Relay: e.CurrentRelay, Initial: e.Initial}
	if directPath(e.Current) {
		seen := t.direct || !t.firstSample.IsZero() && t.firstSample.Before(e.At)
		if !seen && (e.Initial || t.started) {
			value.Direct = "first"
		} else if seen && e.Previous.IsCorePath() && !directPath(e.Previous) {
			value.Direct = "restored"
		}
		t.direct = true
	}
	t.at, t.lastChoice = e.At, e.Current
	if now.Sub(e.At) >= timelineWindow {
		return
	}
	if e.Previous.IsCorePath() {
		t.cell(e.At, string(e.Previous), e.PreviousRelay, false)
	}
	if e.Current.IsCorePath() {
		t.cell(e.At, string(e.Current), e.CurrentRelay, !e.Initial)
	}
	t.changes = append(t.changes, value)
	if len(t.changes) > 12 {
		t.changes = slices.Delete(t.changes, 0, len(t.changes)-12)
	}
}
func (t *trace) quality(q *history.PassiveStats, now time.Time) {
	if q == nil {
		return
	}
	point := Point{At: now.UnixMilli(), Loss: q.LossPercent}
	if len(q.Paths) == 1 && q.Paths[0].Count > 0 {
		p := q.Paths[0]
		point.Path, point.RTT, point.Jitter = p.Path, &p.P50, p.Jitter
	}
	if point.Loss == nil && point.RTT == nil {
		return
	}
	t.points = append(t.points, point)
	if len(t.points) > 60 {
		t.points = slices.Delete(t.points, 0, len(t.points)-60)
	}
}
func (t *trace) update(id string, p *Peer, f full.Frame, now time.Time, tick bool) {
	if c, ok := f.Peers[id]; ok && c.Generation != 0 {
		if t.generation != 0 && t.generation != c.Generation {
			// Events prior to this cut may belong to a different peer generation.
			*t = trace{cursor: f.Cursor, drops: f.Dropped}
		}
		t.generation = c.Generation
	}
	if t.cursor > f.Cursor {
		*t = trace{}
	}
	start := now.Add(-timelineWindow).UnixMilli()
	t.points = slices.DeleteFunc(t.points, func(x Point) bool { return x.At <= start })
	t.changes = slices.DeleteFunc(t.changes, func(e Change) bool { return e.At <= start })
	reliable := t.drops == f.Dropped
	if !reliable {
		t.started = false
	}
	for _, e := range f.Events {
		if e.Sequence > 0 && e.Sequence <= t.cursor {
			continue
		}
		if e.Sequence != t.cursor+1 {
			t.started = false
		}
		t.cursor = e.Sequence
		if e.Peer == id {
			t.event(e, now, reliable)
		}
	}
	if t.cursor != f.Cursor {
		t.started = false
	}
	t.cursor, t.drops = f.Cursor, f.Dropped
	if directPath(p.Path) && t.firstSample.IsZero() {
		t.firstSample = now
	}
	path := string(p.Path)
	switch {
	case p.Expired:
		path = "expired"
	case p.Online != nil && !*p.Online:
		path = "offline"
	case !p.Active && p.Online != nil:
		path = "idle"
	}
	t.cell(now, path, p.Relay, false)
	if tick {
		t.quality(p.Quality, now)
	}
	first := now.Truncate(time.Minute).Add(-14 * time.Minute).UnixMilli()
	t.cells = slices.DeleteFunc(t.cells, func(x Minute) bool { return x.At < first })
	for i := len(t.changes) - 1; i >= 0; i-- {
		p.Recent = append(p.Recent, t.changes[i])
	}
	p.Timeline = slices.Clone(t.cells)
	p.Trend = slices.Clone(t.points)
}
