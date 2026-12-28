// Package derp is the bounded contract for private relay management.
// No VPN credentials, user commands, paths or network destinations are accepted.
package derp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"regexp"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const (
	Version            = "observer-private-1"
	Fresh              = 45 * time.Second
	ApprovalWindow     = 10 * time.Minute
	ConfirmationWindow = 5 * time.Minute
	MaxNodes           = 32
	MaxPlans           = 64
	MaxWire            = 96 << 10
)

var nameRE = regexp.MustCompile("^[a-z][a-z0-9-]{0,39}$")
var nonceRE = regexp.MustCompile("^[0-9a-f]{32}$")
var hashRE = regexp.MustCompile("^[0-9a-f]{64}$")

func Name(s string) bool   { return nameRE.MatchString(s) }
func Digest(s string) bool { return hashRE.MatchString(s) }
func ID(s string) bool     { return nonceRE.MatchString(s) }
func Action(s string) bool {
	switch s {
	case "preflight", "healthcheck", "start", "stop":
		return true
	}
	return false
}
func Changes(s string) bool { return s == "start" || s == "stop" }
func Hash(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Counters are totals for one relay process, never the provider's bill.
// A missing measurement must not be presented as zero.
type Counters struct {
	Clients  int64 `json:"clients"`
	In       int64 `json:"received_bytes"`
	Out      int64 `json:"sent_bytes"`
	Sent     int64 `json:"sent_packets"`
	Received int64 `json:"received_packets"`
	Denied   int64 `json:"denied"`
}
type Report struct {
	Node     string    `json:"node"`
	Version  string    `json:"version"`
	Revision string    `json:"revision"`
	State    string    `json:"state"`
	Endpoint string    `json:"endpoint,omitempty"`
	Since    int64     `json:"since,omitempty"`
	Counters *Counters `json:"counters,omitempty"`
	Checked  int64     `json:"checked,omitempty"`
}

func (r Report) Valid() bool {
	if !Name(r.Node) || r.Version != Version || !Digest(r.Revision) || r.Since < 0 || r.Checked < 0 {
		return false
	}
	switch r.State {
	case "running", "stopped", "unavailable", "login", "unverified", "conflict":
	default:
		return false
	}
	if r.Endpoint != "" {
		ep, e := netip.ParseAddrPort(r.Endpoint)
		if e != nil || !protocol.IsTailnetIP(ep.Addr()) || ep.Addr().Zone() != "" || ep.Addr().Is4In6() || ep.Port() == 0 || ep.String() != r.Endpoint {
			return false
		}
	}
	if r.State == "running" && (r.Endpoint == "" || r.Since == 0 || r.Counters == nil) {
		return false
	}
	if c := r.Counters; c != nil {
		if r.State != "running" || c.Clients < 0 || c.In < 0 || c.Out < 0 || c.Sent < 0 || c.Received < 0 || c.Denied < 0 {
			return false
		}
	}
	return true
}
func (r Report) Allows(action string) bool {
	if !r.Valid() || !Action(action) {
		return false
	}
	switch action {
	case "stop":
		return r.State == "running"
	case "start":
		return r.State == "stopped"
	case "healthcheck":
		return r.State == "running"
	}
	return r.State != "unavailable"
}

type Draft struct {
	Node     string `json:"node"`
	Action   string `json:"action"`
	Revision string `json:"revision"`
}

func (d Draft) Valid() bool { return Name(d.Node) && Action(d.Action) && Digest(d.Revision) }

type Binding struct {
	Draft
	ID      string `json:"id"`
	Version string `json:"version"`
	Issued  int64  `json:"issued"`
	Expires int64  `json:"expires"`
}
type Plan struct {
	Binding
	Digest   string `json:"digest"`
	Phase    string `json:"phase"`
	Approved int64  `json:"approved,omitempty"`
	Deadline int64  `json:"deadline,omitempty"`
}

func (p Plan) Valid() bool {
	if !p.Draft.Valid() || !ID(p.ID) || p.Version != Version || p.Issued <= 0 || p.Expires <= p.Issued || p.Expires-p.Issued != int64(ApprovalWindow/time.Second) || p.Digest != Hash(p.Binding) {
		return false
	}
	switch p.Phase {
	case "awaiting_approval", "cancelled":
		return p.Approved == 0 && p.Deadline == 0
	case "approved", "awaiting_commit", "confirming", "completed", "failed", "rolled_back", "rollback_pending", "reconciling":
		return p.Approved >= p.Issued && p.Approved < p.Expires && p.Deadline > p.Approved && p.Deadline-p.Approved == int64(ConfirmationWindow/time.Second)
	}
	return false
}
func (p Plan) Active() bool {
	switch p.Phase {
	case "awaiting_approval", "approved", "awaiting_commit", "confirming", "rollback_pending", "reconciling":
		return true
	}
	return false
}
func (p Plan) Live(t int64) bool {
	return p.Valid() && t >= p.Approved && t < p.Deadline && (p.Phase == "approved" || p.Phase == "confirming")
}

type Result struct {
	ID     string `json:"id"`
	Digest string `json:"digest"`
	Phase  string `json:"phase"`
}

func (a Result) Matches(p Plan) bool      { return a.ID == p.ID && a.Digest == p.Digest }
func (p Plan) Result(phase string) Result { return Result{p.ID, p.Digest, phase} }

type Poll struct {
	Report Report  `json:"report"`
	Last   *Result `json:"last,omitempty"`
}
type Node struct {
	Report
	Seen int64 `json:"seen"`
}

// Current distinguishes a recent runner heartbeat from a recent service
// check. Bound clock skew at receipt so a future check cannot become usable
// merely by waiting. Preserve the stricter confirmation window separately.
func (n Node) Current(now int64) bool {
	const life = int64(Fresh / time.Second)
	return n.Seen > 0 && n.Checked > 0 && now >= n.Seen && now-n.Seen < life &&
		n.Checked-n.Seen <= 5 && now-n.Checked < life
}

type Overview struct {
	Nodes []Node `json:"nodes"`
	Plans []Plan `json:"plans"`
	Now   int64  `json:"now"`
}

func (o Overview) Valid() bool {
	if len(o.Nodes) > MaxNodes || len(o.Plans) > MaxPlans || o.Now <= 0 {
		return false
	}
	keys := map[string]bool{}
	for _, n := range o.Nodes {
		if !n.Report.Valid() || keys[n.Node] || n.Seen <= 0 {
			return false
		}
		keys[n.Node] = true
	}
	for _, p := range o.Plans {
		if !p.Valid() || !keys[p.Node] {
			return false
		}
	}
	return true
}

type Decision struct {
	Action string `json:"action"`
	ID     string `json:"id"`
	Digest string `json:"digest"`
}
type Task struct {
	Plan *Plan `json:"plan,omitempty"`
}
