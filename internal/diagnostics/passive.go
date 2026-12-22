package diagnostics

import (
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
)

// All strings other than node IDs are fixed codes. Never project a client
// finding, device name, endpoint, raw status message or account identifier.
const RuleVersion = "lite-1"

type Evidence struct {
	Field string    `json:"field"`
	At    time.Time `json:"at"`
}

type Finding struct {
	Rule       string     `json:"rule"`
	Version    string     `json:"version"`
	Source     string     `json:"source"`
	Target     string     `json:"target,omitempty"`
	Monitor    bool       `json:"monitor,omitempty"`
	Start      time.Time  `json:"start"`
	End        time.Time  `json:"end"`
	Until      *time.Time `json:"until,omitempty"`
	Evidence   []Evidence `json:"evidence"`
	Missing    []string   `json:"missing"`
	Confidence string     `json:"confidence"`
	Action     string     `json:"action"`
}

type Report struct {
	At       time.Time `json:"at"`
	Version  string    `json:"version"`
	State    string    `json:"state"`
	Findings []Finding `json:"findings"`
	Missing  []string  `json:"missing"`
}

type Presence struct {
	Node             string
	Expired, Monitor bool
}

type Snapshot struct {
	Source                                         Presence
	Captured, Received, FreshUntil, ReportingUntil *time.Time
	Peers                                          []Presence
}

// Evaluate only uses one authorized observer. A control-plane presence
// indication cannot establish remote reachability or a transport failure.
func Evaluate(s Snapshot, now time.Time) Report {
	out := Report{At: now, Version: RuleVersion, State: "waiting", Findings: []Finding{},
		Missing: []string{"reachability", "rtt", "udp", "mtu", "clock_offset"}}
	if s.Source.Node == "" || s.Captured == nil || s.Received == nil || s.ReportingUntil == nil || s.FreshUntil == nil {
		return out
	}
	if !now.Before(*s.ReportingUntil) {
		out.State = "report_silent"
		return out
	}
	if !now.Before(*s.FreshUntil) {
		out.State = "sample_stale"
		return out
	}
	if s.Captured.Sub(*s.Received) > history.MaxLead || s.Received.After(now) {
		out.State = "check_clock"
		return out
	}
	out.State = "observed"
	check := func(p Presence) {
		if !p.Expired || p.Node == "" {
			return
		}
		out.Findings = append(out.Findings, Finding{
			Rule: "R15", Version: RuleVersion, Source: s.Source.Node, Target: p.Node, Monitor: p.Monitor,
			Start: *s.Captured, End: *s.Captured, Until: s.FreshUntil,
			Evidence: []Evidence{{"key_expired", *s.Captured}},
			Missing:  []string{"reachability"}, Confidence: "high", Action: "check_reauthentication",
		})
	}
	check(s.Source)
	for _, p := range s.Peers {
		check(p)
	}
	return out
}

// RepeatedFallback is bounded by the history change list. Each change is
// independently attested by a continuous pair. Missing evidence between
// changes is never treated as time spent on a relay.
func RepeatedFallback(source, target string, monitor bool, h history.Report) *Finding {
	var refs []Evidence
	var previous time.Time
	for _, c := range h.Changes {
		if (c.From != history.Direct4 && c.From != history.Direct6) || (c.To != history.PeerRelay && c.To != history.DERP) ||
			c.Previous.Before(h.Start) || !c.At.After(c.Previous) || c.At.After(h.End) || c.At.Sub(c.Previous) >= history.Lifetime ||
			!c.Previous.After(previous) {
			continue
		}
		refs = append(refs, Evidence{"direct_to_" + string(c.To), c.At})
		previous = c.At
	}
	if len(refs) < 2 {
		return nil
	}
	missing := []string{"reverse_path", "nat", "udp"}
	if h.Limited || h.ChangeCount > len(h.Changes) || h.Excluded > 0 || h.Totals[history.Gap] > 0 {
		missing = append(missing, "partial_history")
	}
	return &Finding{Rule: "R02", Version: RuleVersion, Source: source, Target: target, Monitor: monitor, Start: h.Start, End: h.End,
		Evidence: refs, Missing: missing, Confidence: "medium", Action: "compare_endpoints"}
}
