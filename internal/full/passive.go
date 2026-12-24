package full

import (
	"bytes"
	"encoding/json"
	"math"
	"slices"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// PassiveHeader opts into the optional read-only projection. A previous
// daemon ignores it, and a previous reader still gets its exact old shape.
const PassiveHeader = "X-Observer-Passive"

// Reading is local-only. Counters span one endpoint generation. RTTUS is
// the bounded suffix of responses on the last uninterrupted preferred path.
type Reading struct {
	Received, Missing, Pongs uint64
	Path                     protocol.PathType
	RTTUS                    []uint32
}

func (r *Reading) UnmarshalJSON(data []byte) error {
	var v struct {
		Received, Missing, Pongs *uint64
		Path                     protocol.PathType
		RTTUS                    []uint32
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if len(data) > 2048 || dec.Decode(&v) != nil || v.Received == nil || v.Missing == nil || v.Pongs == nil {
		return ErrCore
	}
	*r = Reading{*v.Received, *v.Missing, *v.Pongs, v.Path, v.RTTUS}
	if !r.valid() {
		return ErrCore
	}
	return nil
}

func (r Reading) valid() bool {
	if len(r.RTTUS) == 0 {
		return r.Path == protocol.PathTypeUnknown
	}
	return uint64(len(r.RTTUS)) <= r.Pongs && protocol.ValidHeartbeats(r.Path, r.RTTUS)
}

// PassiveDelta compares two verified readings from the same peer, source,
// generation and reader session. Idle counters and old replies yield nil.
func PassiveDelta(a, b Reading, since int64) *protocol.PassiveInterval {
	if !a.valid() || !b.valid() || b.Received < a.Received || b.Missing < a.Missing || b.Pongs < a.Pongs {
		return nil
	}
	rx, gaps := b.Received-a.Received, b.Missing-a.Missing
	if rx > math.MaxUint32 || gaps > math.MaxUint32-rx {
		return nil
	}
	p := &protocol.PassiveInterval{SinceNS: since, Positions: uint32(rx + gaps), Missing: uint32(gaps)}
	if fresh := b.Pongs - a.Pongs; fresh != 0 && len(b.RTTUS) > 0 {
		n := min(fresh, uint64(len(b.RTTUS)))
		p.Limited = fresh > n
		p.Path = b.Path
		p.RTTUS = slices.Clone(b.RTTUS[len(b.RTTUS)-int(n):])
	}
	if !p.Valid() {
		return nil
	}
	return p
}

type passiveBaseline struct {
	session, scope string
	offset         int64
	peers          map[string]passivePeer
}

type passivePeer struct {
	generation uint64
	reading    Reading
}

// Retain only visible, non-expired peers. The initial capture establishes
// a baseline even before the private ACK advertises support for this field.
func (c *Cursor) observePassive(b *protocol.TelemetryBatch, f Frame) *passiveBaseline {
	if len(f.Quality) == 0 {
		return nil
	}
	d := b.Node.LatestDiagnostic
	next := &passiveBaseline{session: b.IdempotencyKey.SessionID, scope: b.TargetNamespaceKey, offset: d.MonotonicOffsetNS, peers: make(map[string]passivePeer, len(f.Quality))}
	prev := c.baseline
	comparable := c.IncludePassive && c.source == f.Source && prev != nil && prev.session == next.session && prev.scope == next.scope &&
		next.offset > prev.offset && next.offset-prev.offset < int64(time.Minute)
	for id, p := range b.Node.Core.Peers {
		r, ok := f.Quality[id]
		if !ok {
			continue
		}
		next.peers[id] = passivePeer{p.Generation, r}
		if comparable {
			if last, ok := prev.peers[id]; ok && last.generation == p.Generation {
				p.Passive = PassiveDelta(last.reading, r, prev.offset)
				b.Node.Core.Peers[id] = p
			}
		}
	}
	return next
}
