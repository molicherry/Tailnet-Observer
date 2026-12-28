package relaysurvey

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestSurveyComparisonWire(t *testing.T) {
	const code = "0123456789abcdef0123456789abcdef"
	start := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC).UnixMilli()
	r := Report{Method: Method, Consent: "local_once", Started: start, Ended: start + 4001, Status: "partial", Sites: []Observation{
		{Position: 1, Outcome: Complete, Attempts: 3, Samples: []time.Duration{21 * time.Millisecond, 32 * time.Millisecond, 23 * time.Millisecond}},
		{Position: 2, Outcome: Timeout, Attempts: 1, Samples: []time.Duration{}},
	}}
	sites := []string{"relay-north", "relay-south"}
	if !r.Valid(2) || r.Valid(1) {
		t.Fatal("site count")
	}
	comparison, ok := r.Compare(code, "network-example", "demo-desktop", sites)
	if !ok {
		t.Fatal("refused voluntary comparison")
	}
	raw, e := json.Marshal(comparison)
	if e != nil || len(raw) > 1800 {
		t.Fatal("unreadable")
	}
	for _, s := range []string{code, "network-example", "demo-desktop", sites[0], sites[1]} {
		if bytes.Contains(raw, []byte(s)) {
			t.Fatal("leaked input")
		}
	}
	reverse, ok := r.Compare(code, "network-example", "other-demo", []string{sites[1], sites[0]})
	if !ok || reverse.Group != comparison.Group || reverse.Origin == comparison.Origin || reverse.Relays[0] != comparison.Relays[1] || reverse.Relays[1] != comparison.Relays[0] {
		t.Fatal("comparison key mismatch")
	}
	for _, s := range [][]string{nil, sites[:1], {sites[0], sites[0]}, {sites[0], "demo-desktop"}, {sites[1], "invalid name"}} {
		if _, ok := r.Compare(code, "network-example", "demo-desktop", s); ok {
			t.Fatal("accepted bad selection")
		}
	}
	for _, c := range []string{"", strings.Repeat("0", 32), code[:31], strings.ToUpper(code), strings.Repeat("z", 32)} {
		if _, ok := r.Compare(c, "network-example", "demo-desktop", sites); ok {
			t.Fatal("accepted bad code")
		}
	}
	r.Sites[0].Samples[0] = 0
	if _, ok := r.Compare(code, "network-example", "demo-desktop", sites); ok {
		t.Fatal("invented timing")
	}
}
