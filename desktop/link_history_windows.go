package main

import (
	"slices"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const (
	linkWindow = 15 * time.Minute
	linkFresh  = 75 * time.Second
)

// A sparse rolling minute, newest first. The sequence records observations,
// never time spent in a state. Only the last eight distinct runs cross IPC.
type LinkMinute struct {
	Ago       int       `json:"ago"`
	At        time.Time `json:"at"`
	States    []string  `json:"states"`
	Relays    []string  `json:"relays,omitempty"` // parallel to States, never from a later inspection
	Switches  int       `json:"switches"`
	Truncated bool      `json:"truncated,omitempty"`
}

type LinkPresence struct {
	At     time.Time `json:"at"`
	Online bool      `json:"online"`
}

// Separate from the window's short-lived row keys. Never retain target labels,
// addresses, credentials or complete core frames. The single tray baseline
// is only for the next counter comparison, never part of the 15-minute trail.
type linkHistory struct {
	owner  controlState
	source string
	at     time.Time
	tray   *linkBaseline
	peers  map[string]*peerHistory
}

type peerHistory struct {
	family                      *familyTrace
	generation, cursor, dropped uint64
	choice                      protocol.PathType
	fromStart, directInJournal  bool
	lastChoice, firstSample     time.Time
	selections                  []LinkChange
	samples                     []linkPoint
	presence                    []LinkPresence
	online                      bool
}

type linkPoint struct {
	at               time.Time
	state            string
	from             protocol.PathType // only an actual switch supplies its previous path
	relay, fromRelay string
}

func (h *linkHistory) observe(b *linkBaseline, state controlState, rows []observedLink) {
	f := state.links.frame
	now := b.at.UTC()
	if !sameOwner(h.owner, b.owner) || h.source != b.source || now.Before(h.at) || now.Sub(h.at) > linkWindow {
		*h = linkHistory{}
	}
	next := make(map[string]*peerHistory, len(rows))
	for i := range rows {
		id, row := rows[i].id, &rows[i].row
		gen := b.peers[id].Generation
		p := h.peers[id]
		if p == nil || p.generation != gen || gen != 0 && (f.Cursor < p.cursor || f.Dropped < p.dropped) {
			p = &peerHistory{generation: gen}
		}
		if gen != 0 {
			change := p.replay(id, f, now)
			p.family = traceFamily(p.family, state, id, *row, change, now)
			row.IPv6 = p.family.evidence()
		}
		p.sample(now, h.at, row)
		next[id] = p
	}
	h.owner, h.source, h.at, h.peers = b.owner, b.source, now, next
}

func directPath(t protocol.PathType) bool {
	return t == protocol.PathTypeDirectIPv4 || t == protocol.PathTypeDirectIPv6
}

// The core journal is global, bounded and non-destructive. Walk it in sequence
// order before taking the newest three details. A missing prefix cannot prove
// a first connection. A prior direct observation is positive evidence even if
// we did not see the start of this peer generation.
func (p *peerHistory) replay(id string, f full.Frame, now time.Time) selectionInterval {
	delta := selectionInterval{gap: p.dropped != f.Dropped}
	p.selections = slices.DeleteFunc(p.selections, func(e LinkChange) bool { return now.Sub(e.At) > linkWindow })
	reliable := p.dropped == f.Dropped
	if !reliable {
		p.fromStart = false
	}
	for _, e := range f.Events {
		if e.Sequence <= p.cursor {
			continue
		}
		if e.Sequence != p.cursor+1 {
			delta.gap = true
			p.fromStart = false
		}
		p.cursor = e.Sequence
		if e.Peer != id {
			continue
		}
		delta.count++
		delta.event = e
		at := e.At.UTC()
		if at.After(now) || at.Before(p.lastChoice) || (now.Sub(at) > linkWindow) != (time.Duration(e.AgeNS) > linkWindow) {
			delta.gap = true
			p.fromStart = false
			continue
		}
		if e.Initial {
			p.fromStart = reliable && p.lastChoice.IsZero()
		} else if p.choice != e.Previous {
			p.fromStart = false
		}
		change := LinkChange{At: at, From: e.Previous, To: e.Current, FromRelay: e.PreviousRelay, ToRelay: e.CurrentRelay}
		if directPath(e.Previous) {
			p.directInJournal = true
		}
		if directPath(e.Current) {
			// LocalAPI reads its journal just before the current selection.
			// A sample from the preceding read can already reflect this very
			// transition. Only an earlier observation proves a prior direct.
			seen := p.directInJournal || !p.firstSample.IsZero() && p.firstSample.Before(at)
			switch {
			case !seen && (e.Initial || p.fromStart):
				change.Direct = "first"
			case seen && e.Previous.IsCorePath() && !directPath(e.Previous):
				change.Direct = "restored"
			}
			p.directInJournal = true
		}
		p.lastChoice, p.choice = at, e.Current
		if now.Sub(at) <= linkWindow {
			p.selections = append(p.selections, change)
		}
	}
	if p.cursor != f.Cursor {
		delta.gap = true
		p.fromStart = false
	}
	p.cursor, p.dropped = f.Cursor, f.Dropped
	if len(p.selections) > ingest.MaxCoreChanges {
		p.selections = slices.Delete(p.selections, 0, len(p.selections)-ingest.MaxCoreChanges)
	}
	return delta
}

func (p *peerHistory) sample(now, prior time.Time, r *ConnectionRow) {
	p.presence = slices.DeleteFunc(p.presence, func(c LinkPresence) bool { return now.Sub(c.At) >= linkWindow })
	if len(p.samples) > 0 && now.After(prior) && now.Sub(prior) <= linkFresh && p.online != r.Online {
		p.presence = append(p.presence, LinkPresence{now, r.Online})
		if len(p.presence) > 12 {
			p.presence = slices.Delete(p.presence, 0, 1)
		}
	}
	p.online = r.Online
	state := string(r.Path)
	switch {
	case !r.Online:
		state = "offline"
	case !r.Active:
		state = "idle"
	case directPath(r.Path) && p.firstSample.IsZero():
		p.firstSample = now
	}
	p.samples = slices.DeleteFunc(p.samples, func(s linkPoint) bool { return now.Sub(s.at) > linkWindow })
	// Manual refreshes must not evict old minutes. The core event stream
	// separately preserves brief switches between these status observations.
	point := linkPoint{at: now, state: state}
	if r.Online && r.Active {
		point.relay = r.RelayName
	}
	if n := len(p.samples); n > 0 && p.samples[n-1].at.Truncate(15*time.Second) == now.Truncate(15*time.Second) {
		p.samples[n-1] = point
	} else {
		p.samples = append(p.samples, point)
	}
}

func (p *peerHistory) render(now time.Time, row *ConnectionRow) {
	row.Presence = slices.Clone(p.presence)
	slices.Reverse(row.Presence)
	for _, e := range slices.Backward(p.selections) {
		if e.To.IsCorePath() && (e.From.IsCorePath() || e.Direct == "first") {
			row.Changes = append(row.Changes, e)
			if len(row.Changes) == 3 {
				break
			}
		}
	}
	points := make([]linkPoint, 0, len(p.samples)+len(p.selections))
	for _, e := range p.selections {
		point := linkPoint{at: e.At, state: string(e.To), relay: e.ToRelay}
		if e.From.IsCorePath() && e.To.IsCorePath() {
			point.from = e.From
			point.fromRelay = e.FromRelay
		}
		points = append(points, point)
	}
	points = append(points, p.samples...)
	slices.SortStableFunc(points, func(a, b linkPoint) int { return a.at.Compare(b.at) })
	for _, point := range points {
		ago := min(14, int(now.Sub(point.at)/time.Minute))
		n := len(row.Timeline)
		if n == 0 || row.Timeline[n-1].Ago != ago {
			row.Timeline = append(row.Timeline, LinkMinute{Ago: ago})
		}
		m := &row.Timeline[len(row.Timeline)-1]
		if point.from != "" {
			m.add(string(point.from), point.fromRelay)
			m.Switches++
		}
		m.add(point.state, point.relay)
		m.At = point.at
	}
	slices.Reverse(row.Timeline)
}

func (m *LinkMinute) add(state, relay string) {
	if !protocol.PathType(state).ValidRelayName(relay) {
		relay = ""
	}
	if n := len(m.States); n > 0 && m.States[n-1] == state &&
		(len(m.Relays) == 0 && relay == "" || len(m.Relays) > 0 && m.Relays[n-1] == relay) {
		return
	}
	if len(m.States) == 8 {
		m.Truncated = true
		m.States = slices.Delete(m.States, 0, 1)
		if len(m.Relays) > 0 {
			m.Relays = slices.Delete(m.Relays, 0, 1)
		}
	}
	if relay != "" || len(m.Relays) > 0 {
		if m.Relays == nil {
			m.Relays = make([]string, len(m.States))
		}
		m.Relays = append(m.Relays, relay)
	}
	m.States = append(m.States, state)
}
