// Package alerts is the receiver's local, read-only incident model (ADR-0125).
// It has no network, SDK, database or control plane dependency.
package alerts

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
)

const Version = "local-1"

const (
	Fallback = "sustained_derp"
	Switches = "path_changes"
	Latency  = "heartbeat_rtt"
	Loss     = "inbound_gaps"
	Silence  = "report_silent"
	Expiry   = "key_expiry"
	Relay    = "relay_health"
	Quota    = "relay_usage"
)

// Subject binds the reader, writer, instance, node and optional peer. No
// component (especially the current human-readable name) is persisted.
func Subject(parts ...string) string {
	h := sha256.Sum256([]byte("observer/alerts/v1\x00" + strings.Join(parts, "\x00")))
	return hex.EncodeToString(h[:])
}

func Digest(s string) bool {
	return len(s) == 64 && strings.Trim(s, "0123456789abcdef") == ""
}

type Policy struct {
	DERPSeconds int64    `json:"derp_seconds"`
	RTTMillis   int64    `json:"rtt_ms"`
	LossPercent int64    `json:"loss_percent"`
	SwitchCount int64    `json:"switch_count"`
	Watch       []string `json:"watch"`
}

func Defaults() Policy { return Policy{30, 100, 2, 3, []string{}} }
func (p Policy) Valid() bool {
	if p.DERPSeconds < 30 || p.DERPSeconds > 90 || p.RTTMillis < 100 || p.RTTMillis > 5000 || p.LossPercent < 1 || p.LossPercent > 50 ||
		p.SwitchCount < 3 || p.SwitchCount > 8 || p.Watch == nil || len(p.Watch) > 50 || !slices.IsSorted(p.Watch) {
		return false
	}
	for i, w := range p.Watch {
		if !Digest(w) || i > 0 && w == p.Watch[i-1] {
			return false
		}
	}
	return true
}

// Times are UTC Unix milliseconds. Values are always finite integers in
// the unit defined by Rule. A zero is meaningful only with a verdict.
type Proof struct {
	Chain     string       `json:"chain,omitempty"`
	From      int64        `json:"from"`
	Through   int64        `json:"through"`
	Expires   int64        `json:"expires"`
	Value     int64        `json:"value"`
	Total     int64        `json:"total,omitempty"`
	Threshold int64        `json:"threshold,omitempty"`
	Reference int64        `json:"reference,omitempty"`
	Path      history.Kind `json:"path,omitempty"`
}

type Key struct {
	Rule    string `json:"rule"`
	Subject string `json:"subject"`
}

func (k Key) valid() bool {
	switch k.Rule {
	case Fallback, Switches, Latency, Loss, Silence, Expiry, Relay, Quota:
		return Digest(k.Subject)
	}
	return false
}

func (p Proof) valid(now int64) bool {
	if p.Chain != "" && !Digest(p.Chain) {
		return false
	}
	if p.From <= 0 || p.From > p.Through || p.Through > now || p.Expires <= p.Through || p.Expires > now+600000 {
		return false
	}
	switch p.Path {
	case "", history.Direct4, history.Direct6, history.DERP, history.PeerRelay:
	default:
		return false
	}
	for _, x := range []int64{p.Value, p.Total, p.Threshold, p.Reference} {
		if x < 0 || x > 1<<53-1 {
			return false
		}
	}
	return true
}

// Missing checks are unknown. Continue can only maintain an already open
// incident when the same evidence window overlaps its last attested sample.
type Check struct {
	Key
	Proof
	Trigger, Continue bool
}

func (c Check) usable(now int64) bool {
	return c.Key.valid() && c.Proof.valid(now) && c.Expires > now && (!c.Continue || c.Trigger)
}

// A replaced series can provide its own evidence. It cannot prove that
// the previous incident recovered, or inherit its acknowledgement.
func (p Proof) replaces(rule string, prior Proof) bool {
	return p.Chain != prior.Chain || rule == Latency && (p.Path != prior.Path || p.From > prior.Through)
}

// Direction operates only on the latest uninterrupted sample suffix.
func (p Policy) Direction(id string, data history.Signals, until time.Time, active map[Key]Proof) []Check {
	e := data.Alert
	if e == nil {
		return nil
	}
	var checks []Check
	appendCheck := func(rule string, from time.Time, trigger, keep bool, value, total, threshold, baseline int64) {
		checks = append(checks, Check{Key{rule, id}, Proof{Chain: e.Chain, From: from.UnixMilli(), Through: e.At.UnixMilli(), Expires: until.UnixMilli(), Value: value, Total: total, Threshold: threshold, Reference: baseline, Path: e.Path}, trigger, keep})
	}
	if !e.StableFrom.IsZero() {
		switch e.Path {
		case history.Direct4, history.Direct6:
			appendCheck(Fallback, e.StableFrom, false, false, 0, 0, p.DERPSeconds, 0)
		case history.DERP:
			start := e.StableFrom
			confirmed := false
			if f := data.Fallback; f != nil && f.LastRelay.Equal(e.At) && f.FirstRelay.Equal(start) && f.Direct.Before(start) {
				confirmed = e.At.Sub(start) >= time.Duration(p.DERPSeconds)*time.Second
			}
			appendCheck(Fallback, start, true, !confirmed, int64(e.At.Sub(start)/time.Second), 0, p.DERPSeconds, 0)
		}
	}
	if !e.SwitchFrom.IsZero() {
		// A short clean suffix cannot clear an earlier burst.
		count := int64(e.Switches)
		if count >= p.SwitchCount || e.At.Sub(e.SwitchFrom) >= 90*time.Second && count == 0 {
			appendCheck(Switches, e.SwitchFrom, count >= p.SwitchCount, false, count, 0, p.SwitchCount, 0)
		}
	}
	if !e.LossFrom.IsZero() && e.Positions >= 100 && e.Missing >= 0 && e.Missing < e.Positions {
		raised := e.Missing*100 >= e.Positions*p.LossPercent
		appendCheck(Loss, e.LossFrom, raised, false, e.Missing, e.Positions, p.LossPercent, 0)
	}
	if !e.RTTFrom.IsZero() && e.MinUS > 0 && e.MaxUS >= e.MinUS {
		baseline := e.BaselineUS
		window := Proof{Chain: e.Chain, From: e.RTTFrom.UnixMilli(), Path: e.Path}
		if prior, ok := active[Key{Latency, id}]; ok && !window.replaces(Latency, prior) {
			baseline = prior.Reference // Never learn the ongoing incident into its own baseline.
		}
		if baseline > 0 {
			bad := func(v int64) bool { return v >= p.RTTMillis*1000 && v > 2*baseline }
			if bad(e.MinUS) || !bad(e.MaxUS) {
				value := e.MinUS
				if !bad(value) {
					value = e.MaxUS
				}
				appendCheck(Latency, e.RTTFrom, bad(e.MinUS), false, value, 3, p.RTTMillis*1000, baseline)
			}
		}
	}
	return checks
}

func (p Policy) KeyHealth(id string, at, until, expires time.Time, expired bool) *Check {
	if expires.IsZero() && !expired {
		return nil
	}
	seconds := max(int64(0), int64(expires.Sub(at)/time.Second))
	if expired {
		seconds = 0
	}
	return &Check{Key{Expiry, id}, Proof{From: at.UnixMilli(), Through: at.UnixMilli(), Expires: until.UnixMilli(), Value: seconds, Threshold: 7 * 86400}, seconds <= 7*86400, false}
}

// Only operators can opt in a known permanent collector. A late delivery
// establishes contact, not a fresh sample, VPN status or peer availability.
func (p Policy) Reporting(id string, last, now time.Time, period int) *Check {
	if !slices.Contains(p.Watch, id) || last.IsZero() || now.Before(last) {
		return nil
	}
	limit := int64(max(120, period*3))
	seconds := int64(now.Sub(last) / time.Second)
	return &Check{Key{Silence, id}, Proof{From: last.UnixMilli(), Through: now.UnixMilli(), Expires: now.Add(time.Minute).UnixMilli(), Value: seconds, Threshold: limit}, seconds >= limit, false}
}
