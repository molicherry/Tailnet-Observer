package main

import (
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// IPv6Evidence describes an association at this endpoint, never a packet
// outage. The path and peer belong to the current, already verified row.
type IPv6Evidence struct {
	Reply     time.Time `json:"reply"`
	Start     time.Time `json:"start"`
	Direct    time.Time `json:"direct"`
	Switch    time.Time `json:"switch"`
	NoReply   time.Time `json:"noReply"`
	Since     time.Time `json:"since"`
	Confirmed time.Time `json:"confirmed"`
}

type selectionInterval struct {
	event full.Change
	count int
	gap   bool
}

// One rolling baseline per visible peer. Its lifetime is bounded by the
// containing peerHistory's identity, connection generation and clock gates.
type familyTrace struct {
	at      time.Time
	checked time.Time
	path    protocol.PathType
	tx, v6  protocol.PathCounters
	proof   IPv6Evidence
}

func (p *familyTrace) evidence() *IPv6Evidence {
	if p == nil || p.proof.Confirmed.IsZero() {
		return nil
	}
	c := p.proof
	return &c
}

func monotonicSend(a, b protocol.PathCounters) bool {
	return b.TxPackets >= a.TxPackets && b.TxBytes >= a.TxBytes
}

func grew(a, b protocol.PathCounters) bool {
	return b.TxPackets > a.TxPackets && b.TxBytes > a.TxBytes
}

// The current relay preference is a separate optional API. If we cannot
// exclude a private override at either end of this interval, abstain.
func traceFamily(prev *familyTrace, state controlState, id string, row ConnectionRow, delta selectionInterval, now time.Time) *familyTrace {
	env, policies := state.links.environment, state.transport
	peer := state.links.frame.Peers[id]
	path := peer.Selected
	const direct6 = protocol.PathTypeDirectIPv6
	if prev == nil && path != direct6 {
		return nil
	}
	if !env.ValidAt(now) || now.Sub(env.At) >= 5*time.Minute || env.UDP6 == "unknown" ||
		!row.Active || !row.Online || row.Exit || row.Path != path || !path.IsCorePath() ||
		!state.prefs.want || state.prefs.shields || policies == nil || policies.Self != string(state.node) ||
		strings.HasPrefix(peer.RelayName, "private/") {
		return nil
	}
	for i := range policies.Paths {
		if policies.Paths[i].Peer == id {
			return nil
		}
	}
	v6, tx := peer.Paths[direct6], peer.Paths[path]
	next := &familyTrace{at: now, checked: env.At, path: path, tx: tx, v6: v6}
	if prev == nil || delta.gap || delta.count > 1 || !prev.at.Before(now) || now.Sub(prev.at) >= time.Minute ||
		env.At.Before(prev.checked) || !monotonicSend(prev.v6, v6) || !monotonicSend(prev.tx, peer.Paths[prev.path]) {
		if path == direct6 && env.UDP6 == "reply" {
			return next
		}
		return nil
	}
	if path == direct6 {
		if env.UDP6 != "reply" {
			return nil
		}
		if prev.path == direct6 && delta.count == 0 {
			switch {
			case grew(prev.tx, tx):
				next.proof = IPv6Evidence{Reply: env.At, Start: prev.at, Direct: now}
			case prev.checked.Equal(env.At) && now.Sub(prev.proof.Direct) < time.Minute:
				next.proof = prev.proof
			}
		}
		return next
	}
	proof := prev.proof
	if proof.Direct.IsZero() || now.Sub(proof.Reply) >= 5*time.Minute {
		return nil
	}
	if prev.path == direct6 {
		e := delta.event
		if delta.count != 1 || e.Initial || e.Previous != direct6 || e.Current != path || !e.At.After(prev.at) || e.At.After(now) ||
			(now.Sub(e.At)-time.Duration(e.AgeNS)).Abs() > 2*time.Second || e.At.Sub(proof.Direct) >= time.Minute ||
			(e.CurrentRelay != "" && e.CurrentRelay != peer.RelayName) {
			return nil
		}
		proof.Switch = e.At.UTC()
	} else if delta.count != 0 || path != prev.path || v6.TxBytes > prev.v6.TxBytes || v6.TxPackets > prev.v6.TxPackets {
		return nil
	}
	if proof.Switch.IsZero() || now.Sub(proof.Switch) >= 2*time.Minute {
		return nil
	}
	// A new positive check after leaving direct IPv6 is counterevidence.
	if env.UDP6 == "reply" {
		if !env.At.Equal(proof.Reply) || now.Sub(proof.Switch) >= time.Minute {
			return nil
		}
	} else {
		if !env.At.After(proof.Direct) || env.At.Sub(proof.Switch).Abs() > time.Minute ||
			!proof.NoReply.IsZero() && !proof.NoReply.Equal(env.At) {
			return nil
		}
		proof.NoReply = env.At
		// Do not use a delta spanning the switch as evidence for the
		// replacement path. Both samples must follow the journal entry.
		if prev.path == path && proof.Confirmed.IsZero() && grew(prev.tx, tx) {
			proof.Since = prev.at
			proof.Confirmed = now
		}
	}
	next.proof = proof
	return next
}
