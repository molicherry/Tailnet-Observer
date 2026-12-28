// Package relaysurvey defines the local, address-free receipt used by
// Full diagnostics. It has no networking or command execution capability.
package relaysurvey

import (
	"bytes"
	"encoding/json"
	"time"
)

const (
	Method    = "private_derp_pair_v1"
	MaxSites  = 2
	Rounds    = 3
	MaxBytes  = 4096
	StepLimit = 3 * time.Second
)

const (
	Complete    = "complete"
	Canceled    = "canceled"
	Unverified  = "unverified"
	Timeout     = "timeout"
	Disabled    = "disabled"
	Expired     = "expired"
	Budget      = "budget"
	Unavailable = "unavailable"
	CloseFailed = "close_failed"
)

type Observation struct {
	Position        int             `json:"position"`
	Outcome         string          `json:"outcome"`
	Attempts        int             `json:"rounds_started"`
	Samples         []time.Duration `json:"verified_rounds_ns"`
	BelowResolution int             `json:"below_clock_resolution"`
}

// Count a fully verified exchange even if it completed in one clock tick.
// A sub-tick measurement is neither a zero-duration RTT nor a missed reply.
func (o Observation) Verified() int { return len(o.Samples) + o.BelowResolution }

func (o *Observation) Record(d time.Duration) {
	if d == 0 {
		o.BelowResolution++
		return
	}
	o.Samples = append(o.Samples, d)
}

type Report struct {
	Method  string        `json:"method"`
	Consent string        `json:"consent"`
	Started int64         `json:"started_ms"`
	Ended   int64         `json:"ended_ms"`
	Status  string        `json:"status"`
	Sites   []Observation `json:"sites,omitempty"`
}

func Refused(status string) Report {
	now := time.Now().UnixMilli()
	return Report{Method: Method, Consent: "local_once", Started: now, Ended: now, Status: status}
}

// Only this canonical, redacted subset is safe to print in either local client.
// Reject extra fields, inconsistent counts and impossible timings.
func ParseReport(raw []byte, count int) (Report, bool) {
	var r Report
	if count < 1 || count > MaxSites || len(raw) > MaxBytes || json.Unmarshal(raw, &r) != nil ||
		r.Method != Method || r.Consent != "local_once" || r.Started <= 0 || r.Started > 253402300799999 || r.Ended < r.Started || r.Ended-r.Started > 15_000 {
		return Report{}, false
	}
	b, e := json.Marshal(r)
	if e != nil || !bytes.Equal(b, raw) {
		return Report{}, false
	}
	if len(r.Sites) == 0 {
		return r, r.Status == Budget || r.Status == Unavailable || r.Status == Disabled || r.Status == Canceled
	}
	if len(r.Sites) != count {
		return Report{}, false
	}
	for i, o := range r.Sites {
		if o.Position != i+1 || o.Samples == nil || o.BelowResolution < 0 || o.BelowResolution > Rounds || o.Attempts < o.Verified() || o.Attempts > Rounds || o.Attempts-o.Verified() > 1 {
			return Report{}, false
		}
		switch o.Outcome {
		case Complete, CloseFailed:
			if o.Verified() != Rounds {
				return Report{}, false
			}
		case Canceled, Unverified, Timeout, Disabled, Expired:
			if o.Verified() >= Rounds {
				return Report{}, false
			}
		default:
			return Report{}, false
		}
		var elapsed time.Duration
		for _, d := range o.Samples {
			if d <= 0 || d >= StepLimit {
				return Report{}, false
			}
			elapsed += d
		}
		if elapsed > time.Duration(r.Ended-r.Started+1)*time.Millisecond {
			return Report{}, false
		}
	}
	return r, r.Status == Overall(r.Sites)
}

func Overall(sites []Observation) string {
	status := Complete
	for _, o := range sites {
		if o.Outcome == Canceled {
			return Canceled
		}
		if o.Outcome != Complete {
			status = "partial"
		}
	}
	return status
}
