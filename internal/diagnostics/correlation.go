package diagnostics

import (
	"cmp"
	"slices"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
)

// A separate, private projection leaves the older lite-1 contract intact.
// All evidence ends at the source collector's captured frame. It does not
// predict the next path or attribute activity to an application.
const CorrelationVersion = "links-1"

type Correlations struct {
	Version  string        `json:"version"`
	At       time.Time     `json:"at"`
	State    string        `json:"state"`
	Findings []Correlation `json:"findings"`
}

type Correlation struct {
	Rule       string         `json:"rule"`
	Source     string         `json:"source"`
	Start      time.Time      `json:"start"`
	End        time.Time      `json:"end"`
	Until      time.Time      `json:"until"`
	Evidence   []LinkEvidence `json:"evidence"`
	Confidence string         `json:"confidence"`
	Missing    []string       `json:"missing"`
	Action     string         `json:"action"`
}

type LinkEvidence struct {
	Target     string    `json:"target"`
	Field      string    `json:"field"`
	Start      time.Time `json:"start"`
	FirstRelay time.Time `json:"first_relay,omitzero"`
}

// CorrelatedLink contains previously filtered evidence for a single business
// peer. A zero ReportingUntil means no unique eligible writer was found.
type CorrelatedLink struct {
	Signals               history.Signals
	Until, ReportingUntil time.Time
	ClockWarning          bool
}

func Correlate(source string, captured, now time.Time, warning bool, links map[string]CorrelatedLink) *Correlations {
	if source == "" || captured.IsZero() || captured.After(now) || now.Sub(captured) >= history.Lifetime {
		return nil
	}
	out := &Correlations{Version: CorrelationVersion, At: now, State: "observed", Findings: []Correlation{}}
	if warning {
		out.State = "check_clock"
		return out
	}
	var changes []LinkEvidence
	var silent []Correlation
	for id, d := range links {
		if id == "" || id == source || !d.Until.After(now) || d.Until.After(captured.Add(history.Lifetime)) {
			continue
		}
		if f := d.Signals.Fallback; f != nil && f.LastRelay.Equal(captured) && !f.Direct.Before(now.Add(-history.DiagnosticLookback)) &&
			f.Direct.Before(f.FirstRelay) && f.FirstRelay.Sub(f.Direct) < history.Lifetime && captured.Sub(f.FirstRelay) >= 30*time.Second {
			changes = append(changes, LinkEvidence{Target: id, Field: "active_fallback", Start: f.Direct, FirstRelay: f.FirstRelay})
		}
		p := d.Signals.Inbound
		if p == nil || !p.End.Equal(captured) || !p.Start.Before(captured) || captured.Sub(p.Start) >= history.Lifetime ||
			d.ReportingUntil.IsZero() || !d.ReportingUntil.Add(history.MaxLead).Before(p.Start) {
			continue
		}
		// The reporting deadline uses the receiver clock, unlike the
		// sender's evidence. Do not combine them during uncertain timing.
		if d.ClockWarning {
			out.State = "check_clock"
			continue
		}
		field := "receive_sequence"
		if p.Heartbeat {
			field = "receive_heartbeat"
		}
		silent = append(silent, Correlation{Rule: "R10", Source: source, Start: d.ReportingUntil, End: captured, Until: d.Until,
			Evidence: []LinkEvidence{{Target: id, Field: field, Start: p.Start}}, Confidence: "low",
			Missing: []string{"agent_state", "report_path", "clock_offset"}, Action: "inspect_reporting"})
	}
	// Anchor a group at its earliest first-relay sample. Do not make
	// A->B and B->C temporal proximity imply A->C proximity.
	slices.SortFunc(changes, func(a, b LinkEvidence) int {
		if n := a.FirstRelay.Compare(b.FirstRelay); n != 0 {
			return n
		}
		return cmp.Compare(a.Target, b.Target)
	})
	for len(changes) >= 2 {
		start, until := changes[0].Start, links[changes[0].Target].Until
		n := 1
		for n < len(changes) && changes[n].FirstRelay.Sub(changes[0].FirstRelay) <= 30*time.Second {
			if changes[n].Start.Before(start) {
				start = changes[n].Start
			}
			if u := links[changes[n].Target].Until; u.Before(until) {
				until = u
			}
			n++
		}
		if n > 1 {
			out.Findings = append(out.Findings, Correlation{Rule: "R01", Source: source, Start: start, End: captured, Until: until,
				Evidence: changes[:n:n], Confidence: "medium", Missing: []string{"udp", "interface", "reverse_path", "selection_reason"}, Action: "compare_local_network"})
		}
		changes = changes[n:]
	}
	slices.SortFunc(silent, func(a, b Correlation) int { return cmp.Compare(a.Evidence[0].Target, b.Evidence[0].Target) })
	out.Findings = append(out.Findings, silent...)
	return out
}
