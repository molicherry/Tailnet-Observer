// Package fullpath is the local, opt-in Full transport control client.
// It is intentionally outside telemetry, the SDK and remote management.
package fullpath

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"slices"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
)

const (
	MaxRelays = 3
	MaxPeers  = 8
	endpoint  = "http://local-tailscaled.sock/localapi/v0/observer/path"
	maxBytes  = 48 << 10
)

var ErrUnavailable = errors.New("local Full path control unavailable")

type Request func(*http.Request) (*http.Response, error)

type Change struct {
	Self   string   `json:"self"`
	Peer   string   `json:"peer"`
	Mode   string   `json:"mode"`
	Relays []string `json:"relays"`
}

func (c Change) Valid() bool {
	if !ingest.ValidID(c.Self) || !ingest.ValidID(c.Peer) || c.Peer == c.Self || len(c.Relays) > MaxRelays {
		return false
	}
	switch c.Mode {
	case "off":
		return len(c.Relays) == 0
	case "manual":
		if len(c.Relays) != 1 {
			return false
		}
	case "assist", "auto":
		if len(c.Relays) == 0 {
			return false
		}
	default:
		return false
	}
	for i, r := range c.Relays {
		if !ingest.ValidID(r) || r == c.Self || r == c.Peer || slices.Contains(c.Relays[:i], r) {
			return false
		}
	}
	return true
}

type Quality struct {
	Sent    int      `json:"sent"`
	Replies int      `json:"replies"`
	Loss    *float64 `json:"loss_pct,omitempty"`
	RTT     *float64 `json:"rtt_ms,omitempty"`
	Jitter  *float64 `json:"jitter_ms,omitempty"`
}
type Candidate struct {
	ID      string  `json:"id"`
	State   string  `json:"state"`
	Quality Quality `json:"quality"`
}
type Path struct {
	Progress *Progress   `json:"progress,omitempty"`
	Peer     string      `json:"peer"`
	Mode     string      `json:"mode"`
	Relay    string      `json:"relay,omitempty"`
	Reason   string      `json:"reason"`
	Direct   Quality     `json:"direct"`
	Relays   []Candidate `json:"relays"`
	Updated  int64       `json:"updated"`
	Sent     uint64      `json:"sent"`
	Received uint64      `json:"received"`
}
type Snapshot struct {
	Self  string `json:"self"`
	Paths []Path `json:"paths"`
}

func (q Quality) valid() bool {
	if q.Sent < 0 || q.Sent > 10 || q.Replies < 0 || q.Replies > q.Sent || (q.Loss == nil) != (q.Sent == 0) || (q.RTT == nil) != (q.Replies == 0) {
		return false
	}
	if q.Loss != nil && (math.IsNaN(*q.Loss) || math.Abs(*q.Loss-100*float64(q.Sent-q.Replies)/float64(q.Sent)) > 0.00001) {
		return false
	}
	if q.RTT != nil && !(*q.RTT > 0 && *q.RTT <= 1500) {
		return false
	}
	return q.Jitter == nil || q.Replies >= 2 && *q.Jitter >= 0 && *q.Jitter <= 1500
}
func knownReason(s string) bool {
	switch s {
	case "connecting", "session_changed", "checking_direct", "checking_relay", "manual", "relay_unavailable",
		"assisting", "waiting_peer", "native", "holding", "direct_recovered", "better_relay", "direct_better", "relaying",
		"cooldown", "direct_unknown", "sampling", "native_preferred", "no_advantage":
		return true
	}
	return false
}
func (p Path) config(self string) Change {
	c := Change{Self: self, Peer: p.Peer, Mode: p.Mode}
	for _, r := range p.Relays {
		c.Relays = append(c.Relays, r.ID)
	}
	return c
}
func (s Snapshot) valid(self string, now time.Time) bool {
	if s.Self != self || !ingest.ValidID(self) || s.Paths == nil || len(s.Paths) > MaxPeers {
		return false
	}
	seen := map[string]bool{}
	for _, p := range s.Paths {
		if seen[p.Peer] || p.Mode == "off" || !p.config(self).Valid() || !knownReason(p.Reason) || !p.Direct.valid() ||
			p.Sent > 1<<53-1 || p.Received > 1<<53-1 || p.Updated < now.Unix()-8 || p.Updated > now.Unix()+2 {
			return false
		}
		if p.Progress != nil && !p.Progress.valid(p) {
			return false
		}
		seen[p.Peer] = true
	}
	for _, p := range s.Paths {
		found := p.Relay == ""
		for _, r := range p.Relays {
			if seen[r.ID] || !r.Quality.valid() {
				return false
			}
			switch r.State {
			case "waiting_peer", "connecting", "probing", "ready":
			default:
				return false
			}
			if r.ID == p.Relay {
				if r.State != "ready" || r.Quality.Replies == 0 {
					return false
				}
				found = true
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// Choice copies the active local setting without the moving sample data.
func (s Snapshot) Choice(peer string) (Change, bool) {
	for _, p := range s.Paths {
		if p.Peer == peer {
			c := p.config(s.Self)
			return c, c.Valid() && c.Mode != "off"
		}
	}
	return Change{}, false
}

func (s Snapshot) Matches(c Change) bool {
	if c.Self != s.Self || !c.Valid() {
		return false
	}
	for _, p := range s.Paths {
		if c.Peer == p.Peer {
			return p.Mode == c.Mode && slices.Equal(c.Relays, p.config(s.Self).Relays)
		}
	}
	return c.Mode == "off"
}

// SameChoice compares user intent, not moving counters or probe results.
func (s Snapshot) SameChoice(other Snapshot, peer string) bool {
	if s.Self == "" || s.Self != other.Self {
		return false
	}
	for _, p := range s.Paths {
		if p.Peer == peer {
			return other.Matches(p.config(s.Self))
		}
	}
	return other.Matches(Change{Self: s.Self, Peer: peer, Mode: "off"})
}

// Refs substitutes client-owned per-session handles or verified local display
// addresses for stable node IDs. It never leaks unresolved IDs to a webview.
func (s Snapshot) Refs(refs map[string]string) ([]View, bool) {
	out := make([]View, 0, len(s.Paths))
	for _, p := range s.Paths {
		p.Peer = refs[p.Peer]
		if p.Peer == "" {
			return nil, false
		}
		if p.Relay != "" {
			p.Relay = refs[p.Relay]
			if p.Relay == "" {
				return nil, false
			}
		}
		p.Relays = slices.Clone(p.Relays)
		for i := range p.Relays {
			p.Relays[i].ID = refs[p.Relays[i].ID]
			if p.Relays[i].ID == "" {
				return nil, false
			}
		}
		hints := p.hints()
		delta := p.difference(time.Now())
		p.Progress = nil
		out = append(out, View{Path: p, Hints: hints, Delta: delta})
	}
	return out, true
}

type localWrite struct{}

// IsWrite confines privileged local transports to requests produced below.
func IsWrite(r *http.Request) bool {
	return r != nil && r.Method == http.MethodPost && r.Context().Value(localWrite{}) == true && r.Body != nil && r.Body != http.NoBody &&
		r.Header.Get("Content-Type") == "application/json" && r.Header.Get("X-Observer-Path") == "1"
}

func Read(ctx context.Context, do Request, self string) (Snapshot, error) {
	return exchange(ctx, do, self, nil)
}
func Apply(ctx context.Context, do Request, c Change) (Snapshot, error) {
	if !c.Valid() {
		return Snapshot{}, ErrUnavailable
	}
	return exchange(ctx, do, c.Self, &c)
}

func exchange(parent context.Context, do Request, self string, c *Change) (Snapshot, error) {
	if do == nil || parent.Err() != nil || !ingest.ValidID(self) {
		return Snapshot{}, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(parent, 1500*time.Millisecond)
	defer cancel()
	method := http.MethodGet
	var body io.Reader
	if c != nil {
		b, err := json.Marshal(c)
		if err != nil || len(b) > 1024 {
			return Snapshot{}, ErrUnavailable
		}
		body = bytes.NewReader(b)
		method = http.MethodPost
		ctx = context.WithValue(ctx, localWrite{}, true)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return Snapshot{}, ErrUnavailable
	}
	if c != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Observer-Path", "1")
	} else {
		req.Header.Set("X-Observer-Decision", "1")
	}
	res, err := do(req)
	if err != nil || res == nil || res.Body == nil {
		return Snapshot{}, ErrUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	defer clear(raw)
	if res.Body.Close() != nil || err != nil || len(raw) > maxBytes || res.StatusCode != http.StatusOK || res.Request == nil ||
		res.Request.URL == nil || res.Request.URL.String() != endpoint || res.Request.Method != method || ctx.Err() != nil {
		return Snapshot{}, ErrUnavailable
	}
	var out Snapshot
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&out) != nil || d.Decode(new(any)) != io.EOF || !out.valid(self, time.Now()) || c != nil && !out.Matches(*c) {
		return Snapshot{}, ErrUnavailable
	}
	for i := range out.Paths {
		p := &out.Paths[i]
		if p.Progress != nil && (c != nil || !p.fresh(time.Now())) {
			p.Progress = nil
		}
	}
	return out, nil
}
