// Package full translates a pinned local daemon's read-only MagicSock
// projection into the common telemetry protocol. No direct network access.
package full

import (
	"errors"
	"math"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

var ErrCore = errors.New("verified Full core snapshot unavailable")

// Frame never contains a public key, control URL, endpoint or payload.
type Frame struct {
	Revision, Self, Source string
	LinuxProfile           string `json:",omitempty"`
	Cursor, Dropped        uint64
	Peers                  map[string]protocol.CorePeer
	Quality                map[string]Reading `json:",omitempty"`
	Events                 []Change
	// Populated inside the Embedded adapter only. A daemon response
	// cannot add a new telemetry field or arbitrary underlay records.
	Dials *DialCounts `json:"-"`
	// AgeMeasuredAt is the in-process instant used to compute AgeNS.
	// A separate daemon cannot share the sampler's monotonic clock.
	AgeMeasuredAt time.Time `json:"-"`
}

type DialCounts struct{ Total, Failed uint64 }
type Change struct {
	PreviousRelay     string `json:"previous_relay,omitempty"`
	CurrentRelay      string `json:"current_relay,omitempty"`
	Initial           bool
	Peer              string
	Sequence          uint64
	At                time.Time
	AgeNS             int64
	Previous, Current protocol.PathType
}

func (f Frame) Valid(self string) bool {
	return f.ValidOn(self, "linux")
}

func (f Frame) ValidOn(self, platform string) bool {
	return f.matchesPlatform(platform) && f.valid(self, false)
}

// The shared 1.106.6 commit alone is not a Linux projection. Preserve the
// strict legacy boundary even when two hosts run identical upstream code.
func (f Frame) matchesPlatform(platform string) bool {
	if !ingest.FullRevisionFor(platform, f.Revision) {
		return false
	}
	if platform == "linux" && f.Revision == ingest.LinuxFullRevision {
		return f.LinuxProfile == ingest.LinuxFullVersion
	}
	return f.LinuxProfile == ""
}

func (f Frame) ValidFor(self, agent string) bool {
	return f.valid(self, ingest.EmbeddedCollector(agent))
}

func (f Frame) valid(self string, embedded bool) bool {
	if f.LinuxProfile != "" && (embedded || f.LinuxProfile != ingest.LinuxFullVersion || f.Revision != ingest.LinuxFullRevision) {
		return false
	}
	if embedded {
		if f.Revision != ingest.EmbeddedRevision || f.Dials == nil || f.Dials.Failed > f.Dials.Total {
			return false
		}
	} else if (f.Revision != ingest.FullRevision && f.Revision != ingest.WindowsFullRevision) || f.Dials != nil || !f.AgeMeasuredAt.IsZero() {
		return false
	}
	if f.Self != self || !ingest.ValidID(self) || !ingest.ValidCoreID(f.Source) ||
		f.Peers == nil || len(f.Peers) > ingest.MaxCorePeers || len(f.Events) > ingest.MaxCoreChanges {
		return false
	}
	for id, p := range f.Peers {
		if id == self || !ingest.ValidID(id) || !ingest.ValidCounter(p) || p.Passive != nil || embedded && p.RelayName != "" {
			return false
		}
	}
	for id, r := range f.Quality {
		if embedded || f.Peers[id].Generation == 0 || !r.valid() {
			return false
		}
	}
	var prev uint64
	for _, e := range f.Events {
		if e.Sequence <= prev || e.Sequence > f.Cursor || e.At.IsZero() || e.AgeNS < 0 || (e.Initial && e.Previous != protocol.PathTypeUnknown) ||
			!e.Previous.ValidRelayName(e.PreviousRelay) || !e.Current.ValidRelayName(e.CurrentRelay) || embedded && (e.PreviousRelay != "" || e.CurrentRelay != "") ||
			f.Peers[e.Peer].Generation == 0 || !e.Previous.IsValid() || !e.Current.IsValid() ||
			e.Previous == protocol.PathTypeMixed || e.Current == protocol.PathTypeMixed || e.Previous == e.Current {
			return false
		}
		prev = e.Sequence
	}
	return true
}

// Cursor belongs to one process/session and is used by the sampling loop.
// Start with a baseline. A service restart must never adopt journal entries
// from before the new authorization, session or target.
type Cursor struct {
	IncludePassive bool
	IncludeRelays  bool
	baseline       *passiveBaseline
	source         string
	platform       string
	last, dropped  uint64
}

// Attach receives a freshly captured private envelope. No path or activity
// is inferred from a peer's configured relay. A map change between LocalAPI
// reads removes the unmatched peer's measurements, never its identity.
func (c *Cursor) Attach(b *protocol.TelemetryBatch, f Frame) error {
	return c.AttachAt(b, f, time.Time{})
}

// AttachAt keeps the sampler's original monotonic reading. Converting the
// diagnostic's capture time to UTC has already discarded that reading.
func (c *Cursor) AttachAt(b *protocol.TelemetryBatch, f Frame, captured time.Time) error {
	if b == nil || b.Node.LatestDiagnostic == nil || b.Node.Core != nil || len(b.Events) != 0 ||
		!ingest.CoreCollector(b.IdempotencyKey.AgentID) || !f.ValidFor(b.Node.Binding.NodeID, b.IdempotencyKey.AgentID) {
		return ErrCore
	}
	n, d, k := &b.Node, b.Node.LatestDiagnostic, &b.IdempotencyKey
	// Sharing a revision never means sharing a session or baseline.
	if c.platform != "" && c.platform != n.OS {
		return ErrCore
	}
	if ingest.FullCollector(k.AgentID) && !f.matchesPlatform(n.OS) {
		return ErrCore
	}
	var lag time.Duration
	if !f.AgeMeasuredAt.IsZero() {
		lag = captured.Sub(f.AgeMeasuredAt)
		if !captured.Equal(d.CapturedAt) || lag < 0 || lag >= ingest.MaxCoreEventAge {
			return ErrCore
		}
	}
	if c.source == f.Source && (f.Cursor < c.last || f.Dropped < c.dropped) {
		return ErrCore
	}
	core := &protocol.CoreSnapshot{SourceID: f.Source, Peers: make(map[string]protocol.CorePeer, len(f.Peers))}
	n.AgentMode, n.UpstreamCommit, n.Core = ingest.WriterMode(k.AgentID), f.Revision, core
	if n.AgentMode == protocol.AgentModeEmbedded {
		n.AgentVersion, n.Capabilities = ingest.EmbeddedVersion, ingest.EmbeddedCapabilities()
		n.Underlay = &protocol.UnderlaySnapshot{SampledAt: d.CapturedAt, TotalDials: f.Dials.Total, FailedDials: f.Dials.Failed}
	} else if n.OS == "windows" {
		n.AgentVersion, n.Capabilities = ingest.WindowsFullVersion, ingest.FullCapabilities()
	} else if n.OS == "android" {
		n.AgentVersion, n.Capabilities = ingest.AndroidFullVersion, ingest.FullCapabilities()
		if f.Revision == ingest.FullRevision {
			n.AgentVersion = ingest.AndroidLegacyVersion
		}
	} else if n.OS == "linux" {
		n.AgentVersion, n.Capabilities = ingest.FullVersion, ingest.FullCapabilities()
		if f.Revision == ingest.LinuxFullRevision {
			n.AgentVersion = ingest.LinuxFullVersion
		}
	} else {
		return ErrCore
	}
	d.Capabilities = n.Capabilities
	for i := range n.Peers {
		p := &n.Peers[i]
		p.PathType, p.Source, p.Confidence = protocol.PathTypeUnknown, protocol.SourceUnknown, protocol.ConfidenceUnknown
		p.LastSeenAt, p.Observed = time.Time{}, false
		if sample, ok := f.Peers[p.PeerNodeID]; ok && !p.Presence.KeyExpired {
			if !c.IncludeRelays || p.Activity != protocol.ActivityActive {
				sample.RelayName = ""
			}
			core.Peers[p.PeerNodeID] = sample
			if p.Activity == protocol.ActivityActive && sample.Selected.IsCorePath() {
				p.Observed, p.LastSeenAt, p.PathType = true, d.CapturedAt, sample.Selected
				p.Source, p.Confidence = protocol.SourceObserved, protocol.ConfidenceHigh
			}
		}
	}
	if c.source == f.Source {
		core.EventGap = f.Dropped != c.dropped || f.Cursor-c.last > ingest.MaxCoreChanges
		// LocalAPI omits retired generations and changes outside the
		// current peer map. The journal cursor advances even for omitted
		// rows, so a small delta alone cannot prove a complete interval.
		seen := c.last
		last := time.Time{}
		var mono int64
		for _, e := range f.Events {
			if e.Sequence <= c.last {
				continue
			}
			if e.Sequence-seen != 1 {
				core.EventGap = true
			}
			seen = e.Sequence
			if e.AgeNS >= int64(ingest.MaxCoreEventAge-lag) {
				core.EventGap = true
				continue
			}
			elapsed := time.Duration(e.AgeNS) + lag
			age := d.CapturedAt.Sub(e.At)
			offset := d.MonotonicOffsetNS - int64(elapsed)
			if core.Peers[e.Peer].Generation == 0 || age < 0 || age >= ingest.MaxCoreEventAge || offset < mono ||
				(age-elapsed).Abs() > time.Second || e.At.Before(last) {
				core.EventGap = true
				continue
			}
			last, mono = e.At, offset
			if len(b.Events) > 0 {
				if k.Sequence >= math.MaxInt64 {
					return ErrCore
				}
				k.Sequence++
			}
			kind, severity := protocol.SelectionChange(e.Previous, e.Current, e.Initial)
			path := &protocol.PathTransition{Previous: e.Previous, Current: e.Current}
			if c.IncludeRelays {
				path.PreviousRelay, path.CurrentRelay = e.PreviousRelay, e.CurrentRelay
			}
			b.Events = append(b.Events, protocol.Event{
				SchemaVersion: protocol.CurrentSchemaVersion, AgentID: k.AgentID, InstanceID: k.InstanceID, SessionID: k.SessionID,
				TailnetID: n.Binding.TailnetID, SourceNodeID: f.Self, TargetNodeID: e.Peer, Sequence: k.Sequence,
				ObservedAt: e.At.UTC(), MonotonicOffsetNS: offset, CounterSourceID: f.Source, Event: kind, Severity: severity,
				Path: path, ReasonCode: "unknown",
				Source: protocol.SourceObserved, Confidence: protocol.ConfidenceHigh,
			})
		}
		core.EventGap = core.EventGap || seen != f.Cursor
	} else if c.source != "" {
		core.EventGap = true
	}
	next := c.observePassive(b, f)
	if !ingest.ValidBatchForChannel(b, d.TransportMode) {
		return ErrCore
	}
	c.baseline = next
	c.platform = n.OS
	c.source, c.last, c.dropped = f.Source, f.Cursor, f.Dropped
	return nil
}
