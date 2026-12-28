package relayprobe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"sync"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/relaysurvey"
	"tailscale.com/net/tsaddr"
)

const (
	Port   uint16 = 33433
	MaxRun        = 9 * time.Second

	spacing = 200 * time.Millisecond
)

type Candidate struct {
	Node string     `json:"node"`
	IPv4 netip.Addr `json:"ipv4"`
}

// Plan is confidential, belongs only on the one-shot local control socket,
// and must never be included in a report, profile or telemetry queue.
type Plan struct {
	Check     bool        `json:"check,omitempty"`
	SystemDNS bool        `json:"system_dns,omitempty"`
	Network   string      `json:"network"`
	Self      string      `json:"self"`
	Sites     []Candidate `json:"sites"`
}

func CandidateIP(ip netip.Addr) bool {
	return ip.Is4() && tsaddr.IsTailscaleIPv4(ip) && ip != tsaddr.TailscaleServiceIP()
}

// Only a relay plan may reach the relay transport. An authenticated
// packet-check grant is deliberately not fungible with a relay grant.
func (p Plan) Valid() bool      { return !p.Check && !p.SystemDNS && p.validSites() }
func (p Plan) ValidCheck() bool { return p.Check && len(p.Sites) == 1 && p.validSites() }
func (p Plan) validSites() bool {
	if !ingest.ValidID(p.Self) || !ingest.ValidID(p.Network) || len(p.Sites) < 1 || len(p.Sites) > relaysurvey.MaxSites {
		return false
	}
	for i, c := range p.Sites {
		if !ingest.ValidID(c.Node) || c.Node == p.Self || !CandidateIP(c.IPv4) {
			return false
		}
		for _, prev := range p.Sites[:i] {
			if c.Node == prev.Node || c.IPv4 == prev.IPv4 {
				return false
			}
		}
	}
	return true
}

func ParsePlan(raw []byte) (Plan, bool) {
	var p Plan
	if len(raw) > 2048 || json.Unmarshal(raw, &p) != nil || (!p.Valid() && !p.ValidCheck()) {
		return Plan{}, false
	}
	b, e := json.Marshal(p)
	return p, e == nil && bytes.Equal(b, raw)
}

// Verifier runs both before traffic and after measuring. A changed network,
// candidate or local policy invalidates the sample. Only dial opens a socket.
type Verifier func(context.Context, Candidate) bool
type Connector func(context.Context, Candidate) (net.Conn, error)
type Permit func(context.Context) bool

// Run is for a previously validated and reserved plan. The deadline is the
// expiry returned by the shared ledger. No result contains a host identifier.
func Run(parent context.Context, plan Plan, until time.Time, permit Permit, verify Verifier, dial Connector) relaysurvey.Report {
	if !plan.Valid() || permit == nil || verify == nil || dial == nil || !until.After(time.Now()) || time.Until(until) > MaxRun {
		return relaysurvey.Refused(relaysurvey.Unavailable)
	}
	ctx, cancel := context.WithDeadline(parent, until)
	defer cancel()
	r := relaysurvey.Refused(relaysurvey.Unavailable)
	r.Sites = make([]relaysurvey.Observation, len(plan.Sites))
	var group sync.WaitGroup
	for i, c := range plan.Sites {
		group.Go(func() { r.Sites[i] = measure(ctx, i+1, c, permit, verify, dial) })
	}
	group.Wait()
	r.Status = relaysurvey.Overall(r.Sites)
	r.Ended = time.Now().UnixMilli()
	return r
}

func stopped(ctx context.Context, permit Permit) string {
	switch ctx.Err() {
	case context.Canceled:
		return relaysurvey.Canceled
	case context.DeadlineExceeded:
		return relaysurvey.Expired
	}
	if !permit(ctx) {
		return relaysurvey.Disabled
	}
	return ""
}

func failure(parent, step context.Context, permit Permit, err error) string {
	if reason := stopped(parent, permit); reason != "" {
		return reason
	}
	if errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) || errors.Is(step.Err(), context.DeadlineExceeded) {
		return relaysurvey.Timeout
	}
	if deadline, ok := step.Deadline(); ok && !time.Now().Before(deadline) {
		return relaysurvey.Timeout
	}
	return relaysurvey.Unverified
}

func measure(ctx context.Context, pos int, c Candidate, permit Permit, verify Verifier, dial Connector) (o relaysurvey.Observation) {
	o = relaysurvey.Observation{Position: pos, Outcome: relaysurvey.Unverified, Samples: make([]time.Duration, 0, relaysurvey.Rounds)}
	if why := stopped(ctx, permit); why != "" {
		o.Outcome = why
		return
	}
	// Establish both channels once. A failed handshake starts zero rounds.
	setup, stop := context.WithTimeout(ctx, relaysurvey.StepLimit)
	pair, _, err := Open(setup, func(call context.Context) (net.Conn, error) {
		if !verify(call, c) || stopped(call, permit) != "" {
			return nil, errProtocol
		}
		return dial(call, c)
	})
	if err != nil {
		o.Outcome = failure(ctx, setup, permit, err)
		stop()
		return
	}
	stop()
	defer func() {
		if pair.Close() != nil && o.Outcome == relaysurvey.Complete {
			o.Outcome = relaysurvey.CloseFailed
		}
	}()
	for i := 0; i < relaysurvey.Rounds; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				o.Outcome = stopped(ctx, permit)
				return
			case <-time.After(spacing):
			}
		}
		call, cancel := context.WithTimeout(ctx, relaysurvey.StepLimit)
		if !verify(call, c) || stopped(call, permit) != "" {
			o.Outcome = failure(ctx, call, permit, nil)
			cancel()
			return
		}
		o.Attempts++
		v, e := pair.Round(call)
		if e != nil || v.RoundTrip < 0 || v.RoundTrip >= relaysurvey.StepLimit || !verify(call, c) || stopped(call, permit) != "" {
			o.Outcome = failure(ctx, call, permit, e)
			cancel()
			return
		}
		cancel()
		o.Record(v.RoundTrip)
	}
	o.Outcome = relaysurvey.Complete
	return
}
