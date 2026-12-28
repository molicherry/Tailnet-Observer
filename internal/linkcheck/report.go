// Package linkcheck defines the closed, local-only packet check format.
// It has no command transport, collector access, or network side effects.
package linkcheck

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const (
	Version  = "icmp4_df_1"
	Count    = 3
	Small    = 44 // inner IPv4 + ICMP + 16 random bytes
	Large    = 1228
	MaxBytes = 2048
	MaxRun   = 9 * time.Second

	Complete    = "complete"
	Unavailable = "unavailable"
	Canceled    = "canceled"
	Budget      = "budget"
	Disabled    = "disabled"
	Expired     = "expired"

	Reply        = "reply"
	Timeout      = "timeout"
	PacketTooBig = "too_big"
	NotChecked   = "not_checked"
	Resolved     = "resolved"
	NoAnswer     = "no_answer"
	Skipped      = "skipped"

	Exact     = "match"
	Different = "other"
	Missing   = "missing"
	Fake      = "fake"
	Mixed     = "mixed"
)

type Echo struct {
	Bytes   int    `json:"bytes"`
	Outcome string `json:"outcome"`
	RTTUS   int64  `json:"rttUs,omitempty"`
}

type DNS struct {
	Status string `json:"status"`
	IPv4   string `json:"ipv4,omitempty"`
	IPv6   string `json:"ipv6,omitempty"`
}

type Report struct {
	Method  string            `json:"method"`
	Status  string            `json:"status"`
	Started int64             `json:"started,omitempty"`
	Ended   int64             `json:"ended,omitempty"`
	Path    protocol.PathType `json:"selected,omitempty"`
	Echoes  []Echo            `json:"echoes,omitempty"`
	DNS     DNS               `json:"dns"`
}

func Refused(status string) Report {
	return Report{Method: Version, Status: status, DNS: DNS{Status: NotChecked}}
}

func Size(i int) int {
	if i == 1 {
		return Large
	}
	if i == 0 || i == 2 {
		return Small
	}
	return 0
}

func (e Echo) Valid(index int) bool {
	if index < 0 || index >= Count || e.Bytes != Size(index) {
		return false
	}
	switch e.Outcome {
	case Reply:
		return e.RTTUS > 0 && e.RTTUS <= int64(3*time.Second/time.Microsecond)
	case Timeout, PacketTooBig:
		return e.RTTUS == 0
	}
	return false
}

func (d DNS) Valid(requested bool) bool {
	if !requested {
		return d == (DNS{Status: NotChecked})
	}
	if d.Status == Skipped || d.Status == NoAnswer {
		return d.IPv4 == "" && d.IPv6 == ""
	}
	valid := func(s string) bool { return s == Missing || s == Exact || s == Mixed || s == Different }
	return d.Status == Resolved && (valid(d.IPv4) || d.IPv4 == Fake) && valid(d.IPv6) && (d.IPv4 != Missing || d.IPv6 != Missing)
}

func (r Report) Valid(dns bool) bool {
	if r.Method != Version {
		return false
	}
	switch r.Status {
	case Budget, Unavailable, Disabled, Canceled, Expired:
		return r.Started == 0 && r.Ended == 0 && r.Echoes == nil && r.Path == "" && r.DNS.Valid(false)
	case Complete:
		if r.Started <= 0 || r.Ended < r.Started || r.Ended-r.Started > MaxRun.Milliseconds() ||
			!r.DNS.Valid(dns) || len(r.Echoes) != Count || (!r.Path.IsCorePath() && r.Path != protocol.PathTypeUnknown) {
			return false
		}
		var total int64
		for i, e := range r.Echoes {
			if !e.Valid(i) {
				return false
			}
			total += e.RTTUS
		}
		// A pair of integer-millisecond timestamps can lose a fraction
		// of a millisecond. They cannot hide a seconds-long clock step.
		return total/1000 <= r.Ended-r.Started
	default:
		return false
	}
}

// Parse rejects alternate encodings including hidden extension fields,
// duplicate keys, a different method and an unsolicited DNS lookup.
func Parse(raw []byte, dns bool) (Report, bool) {
	var r Report
	raw = bytes.TrimSuffix(raw, []byte{'\n'})
	if len(raw) > MaxBytes || json.Unmarshal(raw, &r) != nil || !r.Valid(dns) {
		return Report{}, false
	}
	b, e := json.Marshal(r)
	if e != nil || !bytes.Equal(raw, b) {
		return Report{}, false
	}
	return r, true
}

// Compare returns only per-family categories. DNS output never becomes
// a destination and never establishes that the peer is reachable.
func Compare(expected, addresses []netip.Addr) DNS {
	empty := DNS{Status: NoAnswer}
	if len(addresses) == 0 || len(addresses) > 32 || len(expected) < 1 || len(expected) > 2 {
		return empty
	}
	var v4, v6 netip.Addr
	for _, ip := range expected {
		if !protocol.IsTailnetIP(ip) || ip.Is4In6() {
			return empty
		}
		if ip.Is4() {
			if v4.IsValid() {
				return empty
			}
			v4 = ip
		} else {
			if v6.IsValid() {
				return empty
			}
			v6 = ip
		}
	}
	if !v4.IsValid() {
		return empty
	}
	d := DNS{Status: Resolved, IPv4: Missing, IPv6: Missing}
	for _, ip := range addresses {
		if !ip.IsValid() || ip.Zone() != "" {
			return empty
		}
		ip = ip.Unmap()
		field, want := &d.IPv6, v6
		if ip.Is4() {
			field, want = &d.IPv4, v4
		}
		value := Different
		if protocol.IsFakeIP(ip) {
			value = Fake
		} else if ip == want {
			value = Exact
		}
		if *field == Missing {
			*field = value
		} else if *field != value {
			*field = Mixed
		}
	}
	return d
}

// Clues are calculated from authenticated, current check results only.
// A kernel size error is a fact of its own, not a missing response.
func (r Report) Clues() (size, dns bool) {
	if r.Status != Complete || !r.Valid(r.DNS.Status != NotChecked) {
		return false, false
	}
	a, b, c := r.Echoes[0], r.Echoes[1], r.Echoes[2]
	size = r.Path.IsCorePath() && a.Outcome == Reply && b.Outcome == Timeout && c.Outcome == Reply
	dns = (a.Outcome == Reply || b.Outcome == Reply || c.Outcome == Reply) && r.DNS.Status == Resolved && r.DNS.IPv4 == Fake && (r.DNS.IPv6 == Missing || r.DNS.IPv6 == Different)
	return size, dns
}
