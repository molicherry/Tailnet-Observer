package ingest

import (
	"math"
	"strconv"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const (
	ProbeReasonDERP  = "direct_to_derp"
	ProbeReasonRTT   = "high_rtt"
	ProbeReasonFocus = "focus"
	ProbeReceived    = "received"
	ProbeTimeout     = "timeout"
	ProbeUnavailable = "unavailable"
	ProbeCanceled    = "canceled"
	ProbeHourlyLimit = 12
	ProbeAttempts    = 3
)

// ProbeFields is both the accepted event projection and the public-safe part
// of a private history result. Arbitrary attributes and error text cannot pass.
type ProbeFields struct {
	Peer          string            `json:"-"` // for grouping private multi-link reads only
	At            time.Time         `json:"at"`
	Method        string            `json:"method"`
	Trigger       string            `json:"trigger"`
	Outcome       string            `json:"outcome"`
	Path          protocol.PathType `json:"path"`
	Attempt       int               `json:"attempt"`
	HourlySession int               `json:"hourly_session"`
	RTTMs         *float64          `json:"rtt_ms"`
}

func ProbeResult(e protocol.Event) (ProbeFields, bool) {
	a := e.Attributes
	var empty ProbeFields
	if e.Event != protocol.EventProbeCompleted || e.Source != protocol.SourceProbed || e.Confidence != protocol.ConfidenceHigh || e.Severity != protocol.SeverityInfo ||
		e.Path != nil || len(a) != 5 || (a["method"] != "disco" && a["method"] != "icmp") || e.Activity != "" || e.Message != "" || e.Diagnostic != nil || e.Underlay != nil ||
		e.Traffic != nil || e.ArbitrationCause != "" || !e.SentAt.IsZero() {
		return empty, false
	}
	attempt, err := strconv.Atoi(a["attempt"])
	if err != nil || attempt < 1 || attempt > ProbeAttempts || strconv.Itoa(attempt) != a["attempt"] {
		return empty, false
	}
	used, err := strconv.Atoi(a["hourly_session"])
	if err != nil || used < 1 || used > ProbeHourlyLimit || strconv.Itoa(used) != a["hourly_session"] {
		return empty, false
	}
	switch e.ReasonCode {
	case ProbeReasonDERP, ProbeReasonRTT:
	case ProbeReasonFocus:
		if attempt != 1 {
			return empty, false
		}
	default:
		return empty, false
	}
	path := protocol.PathType(a["path"])
	if !validSelection(path) || a["method"] == "icmp" && (path != protocol.PathTypeUnknown || e.ReasonCode != ProbeReasonFocus) {
		return empty, false
	}
	switch a["outcome"] {
	case ProbeReceived:
		if e.RTTMs == nil || math.IsNaN(*e.RTTMs) || *e.RTTMs <= 0 || *e.RTTMs > 3000 {
			return empty, false
		}
	case ProbeTimeout, ProbeUnavailable, ProbeCanceled:
		if e.RTTMs != nil || path != protocol.PathTypeUnknown {
			return empty, false
		}
	default:
		return empty, false
	}
	return ProbeFields{At: e.ObservedAt, Method: a["method"], Trigger: e.ReasonCode, Path: path, Outcome: a["outcome"], Attempt: attempt, HourlySession: used, RTTMs: e.RTTMs}, true
}
