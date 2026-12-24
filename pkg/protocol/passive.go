package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"time"
)

// PassiveInterval is private Full evidence for (SinceNS, captureOffset].
// It contains no transport sequence numbers or identifiers. The receiver
// must independently match the left boundary to the preceding frame.
type PassiveInterval struct {
	SinceNS   int64    `json:"since_ns"`
	Positions uint32   `json:"positions"`
	Missing   uint32   `json:"missing"`
	Path      PathType `json:"path,omitempty"`
	RTTUS     []uint32 `json:"rtt_us,omitempty"`
	Limited   bool     `json:"limited,omitempty"`
}

const MaxPassiveRTT = 24

func ValidHeartbeats(path PathType, values []uint32) bool {
	if len(values) == 0 || len(values) > MaxPassiveRTT ||
		(path != PathTypeDirectIPv4 && path != PathTypeDirectIPv6 && path != PathTypePeerRelay) {
		return false
	}
	for _, n := range values {
		if n == 0 || n > 10_000_000 {
			return false
		}
	}
	return true
}

func (p PassiveInterval) Valid() bool {
	if p.SinceNS < 0 || p.Missing > p.Positions {
		return false
	}
	if len(p.RTTUS) == 0 {
		return p.Positions > 0 && p.Path == "" && !p.Limited
	}
	return ValidHeartbeats(p.Path, p.RTTUS)
}

func (p PassiveInterval) EndsAt(offset int64) bool {
	return p.SinceNS >= 0 && offset > p.SinceNS && offset-p.SinceNS < int64(time.Minute)
}

// An omitted count must never turn a partial message into a zero-loss sample.
func (p *PassiveInterval) UnmarshalJSON(raw []byte) error {
	var v struct {
		SinceNS   *int64   `json:"since_ns"`
		Positions *uint32  `json:"positions"`
		Missing   *uint32  `json:"missing"`
		Path      PathType `json:"path"`
		RTTUS     []uint32 `json:"rtt_us"`
		Limited   bool     `json:"limited"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if len(raw) > 2048 || dec.Decode(&v) != nil || v.SinceNS == nil || v.Positions == nil || v.Missing == nil {
		return errors.New("incomplete passive interval")
	}
	next := PassiveInterval{SinceNS: *v.SinceNS, Positions: *v.Positions, Missing: *v.Missing, Path: v.Path, RTTUS: v.RTTUS, Limited: v.Limited}
	if !next.Valid() {
		return errors.New("invalid passive interval")
	}
	*p = next
	return nil
}
