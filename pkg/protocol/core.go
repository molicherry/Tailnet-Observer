package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
)

// CoreSnapshot contains cumulative MagicSock counters and optional, bounded
// interval evidence from the same Full daemon. The daemon
// chooses a new opaque source at startup. Generation identifies one endpoint
// lifetime within the source. Zero and an absent peer are different evidence.
// The server, never the sender, computes deltas for a continuous window.
type CoreSnapshot struct {
	SourceID string              `json:"source_id"`
	Peers    map[string]CorePeer `json:"peers"`
	EventGap bool                `json:"event_gap,omitempty"`
}

// CorePeer.Selected is the current selection, not proof of traffic. Paths
// contains all four transport families, even for an idle peer.
type CorePeer struct {
	Generation uint64                    `json:"generation"`
	Selected   PathType                  `json:"selected"`
	Paths      map[PathType]PathCounters `json:"paths"`
	Passive    *PassiveInterval          `json:"passive,omitempty"`
}

type PathCounters struct {
	TxBytes   uint64 `json:"tx_bytes"`
	RxBytes   uint64 `json:"rx_bytes"`
	TxPackets uint64 `json:"tx_packets"`
	RxPackets uint64 `json:"rx_packets"`
}

// Missing values must not become a zero baseline on the next report.
func (c *PathCounters) UnmarshalJSON(raw []byte) error {
	var v struct {
		TxBytes   *uint64 `json:"tx_bytes"`
		RxBytes   *uint64 `json:"rx_bytes"`
		TxPackets *uint64 `json:"tx_packets"`
		RxPackets *uint64 `json:"rx_packets"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&v) != nil || v.TxBytes == nil || v.RxBytes == nil || v.TxPackets == nil || v.RxPackets == nil {
		return errors.New("incomplete path counters")
	}
	*c = PathCounters{TxBytes: *v.TxBytes, RxBytes: *v.RxBytes, TxPackets: *v.TxPackets, RxPackets: *v.RxPackets}
	return nil
}

func CorePaths() [4]PathType {
	return [4]PathType{PathTypeDirectIPv4, PathTypeDirectIPv6, PathTypePeerRelay, PathTypeDERP}
}

func (p PathType) IsCorePath() bool {
	return p == PathTypeDirectIPv4 || p == PathTypeDirectIPv6 || p == PathTypePeerRelay || p == PathTypeDERP
}

// Full transitions carry evidence of selection only. No reason, liveness
// or actual traffic can be inferred from the control plane's home DERP.
func SelectionChange(prev, next PathType, initial bool) (EventType, Severity) {
	switch {
	case initial && prev == PathTypeUnknown && next.IsCorePath():
		return EventPathSelected, SeverityInfo
	case (prev == PathTypeDirectIPv4 || prev == PathTypeDirectIPv6) && (next == PathTypeDERP || next == PathTypePeerRelay):
		return EventPathDegraded, SeverityWarn
	case (prev == PathTypeDERP || prev == PathTypePeerRelay) && (next == PathTypeDirectIPv4 || next == PathTypeDirectIPv6):
		return EventPathRecovered, SeverityInfo
	default:
		return EventPathChanged, SeverityInfo
	}
}
