package manager

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/derpipc"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

var denied = derpipc.ErrDenied

type State struct {
	Data  d.Overview `json:"data"`
	Audit []Entry    `json:"audit"`
}
type Entry struct {
	At     int64  `json:"at"`
	Actor  string `json:"actor"`
	Node   string `json:"node"`
	Action string `json:"action"`
	ID     string `json:"id"`
	Digest string `json:"digest"`
	Phase  string `json:"phase"`
}

type Manager struct {
	mu    sync.Mutex
	now   func() time.Time
	save  func(context.Context, State) error
	state State
}

func Open(path string) (*Manager, error) {
	m := &Manager{now: time.Now, save: func(ctx context.Context, s State) error { return derpipc.Save(ctx, path, s) }}
	if err := derpipc.Load(path, &m.state); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, denied
		}
		m.state = State{Data: d.Overview{Now: time.Now().Unix(), Nodes: []d.Node{}, Plans: []d.Plan{}}}
	}
	if !m.state.Data.Valid() {
		return nil, denied
	}
	return m, nil
}
func (s *State) record(p d.Plan, actor string) {
	if len(s.Audit) >= maxAudit {
		s.Audit = slices.Clone(s.Audit[len(s.Audit)-(maxAudit-1):])
	}
	s.Audit = append(s.Audit, Entry{s.Data.Now, actor, p.Node, p.Action, p.ID, p.Digest, p.Phase})
}
func (s *State) change(p *d.Plan, actor, phase string) { p.Phase = phase; s.record(*p, actor) }
func (s *State) node(name string) *d.Node {
	for i := range s.Data.Nodes {
		if s.Data.Nodes[i].Node == name {
			return &s.Data.Nodes[i]
		}
	}
	return nil
}
func (s *State) active(name string) *d.Plan {
	for i := range s.Data.Plans {
		p := &s.Data.Plans[i]
		if p.Node == name && p.Active() {
			return p
		}
	}
	return nil
}
func (s *State) validTarget(p d.Draft, checkAction bool) bool {
	n := s.node(p.Node)
	return n != nil && n.Current(s.Data.Now) && n.Revision == p.Revision && (!checkAction || n.Allows(p.Action))
}

// An overview is also returned to callers outside the transaction. A
// report contains a pointer, so cloning the outer slice alone is not enough.
func (s State) clone() State {
	s.Data.Nodes = slices.Clone(s.Data.Nodes)
	for i, n := range s.Data.Nodes {
		if n.Counters != nil {
			c := *n.Counters
			s.Data.Nodes[i].Counters = &c
		}
	}
	s.Data.Plans = slices.Clone(s.Data.Plans)
	s.Audit = slices.Clone(s.Audit)
	return s
}

func (s *State) next(now int64) State {
	cp := s.clone()
	cp.Data.Now = now
	for i := range cp.Data.Plans {
		p := &cp.Data.Plans[i]
		switch {
		case p.Phase == "awaiting_approval" && (now >= p.Expires || now < p.Issued):
			cp.change(p, "clock", "cancelled")
		case p.Active() && p.Approved != 0 && (now >= p.Deadline || now < p.Approved) && p.Phase != "rollback_pending" && p.Phase != "reconciling":
			phase := "failed"
			if p.Phase == "confirming" {
				// A commit can have reached the relay even if its receipt
				// did not reach us. Never reissue a decision after expiry.
				phase = "reconciling"
			} else if d.Changes(p.Action) {
				phase = "rollback_pending"
			}
			cp.change(p, "clock", phase)
		}
	}
	return cp
}

// Mutations are serialized, and no instruction is handed to a runner
// before both its authorization and its audit entry are durable.
func (m *Manager) transaction(ctx context.Context, fn func(*State) error) (State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return State{}, err
	}
	next := m.state.next(m.now().Unix())
	if err := fn(&next); err != nil {
		return State{}, err
	}
	if !next.Data.Valid() {
		return State{}, denied
	}
	if err := m.save(ctx, next); err != nil {
		return State{}, err
	}
	m.state = next.clone()
	return next, nil
}

func (m *Manager) View() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state.next(m.now().Unix())
}

func (m *Manager) Draft(ctx context.Context, req d.Draft) (d.Overview, error) {
	s, e := m.transaction(ctx, func(s *State) error {
		if !req.Valid() || !s.validTarget(req, true) || s.active(req.Node) != nil {
			return denied
		}
		for _, p := range s.Data.Plans {
			// Match the relay's persistent replay fence (second precision).
			if p.Node == req.Node && p.Approved != 0 && p.Issued >= s.Data.Now {
				return denied
			}
		}
		if len(s.Data.Plans) >= d.MaxPlans {
			i := slices.IndexFunc(s.Data.Plans, func(p d.Plan) bool { return !p.Active() })
			if i < 0 {
				return denied
			}
			s.Data.Plans = slices.Delete(s.Data.Plans, i, i+1)
		}
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return err
		}
		b := d.Binding{Draft: req, ID: hex.EncodeToString(nonce[:]), Issued: s.Data.Now, Expires: s.Data.Now + int64(d.ApprovalWindow/time.Second), Version: d.Version}
		p := d.Plan{Binding: b, Digest: d.Hash(b), Phase: "awaiting_approval"}
		s.Data.Plans = append(s.Data.Plans, p)
		s.record(p, "server")
		return nil
	})
	return s.Data, e
}

// Decide is wired only to a separate UID-restricted local admin socket.
// It is deliberately not part of Server's interface.
func (m *Manager) Decide(ctx context.Context, cmd d.Decision) (d.Overview, error) {
	state, e := m.transaction(ctx, func(s *State) error {
		for i := range s.Data.Plans {
			p := &s.Data.Plans[i]
			if p.ID != cmd.ID || p.Digest != cmd.Digest {
				continue
			}
			switch cmd.Action {
			case "approve":
				if p.Phase != "awaiting_approval" || !s.validTarget(p.Draft, true) {
					return denied
				}
				p.Approved = s.Data.Now
				p.Deadline = s.Data.Now + int64(d.ConfirmationWindow/time.Second)
				s.change(p, "operator", "approved")
			case "reject":
				if p.Phase != "awaiting_approval" {
					return denied
				}
				s.change(p, "operator", "cancelled")
			case "commit":
				if p.Phase != "awaiting_commit" || !d.Changes(p.Action) || !s.validTarget(p.Draft, false) {
					return denied
				}
				n := s.node(p.Node)
				if !changed(*p, n.Report) || n.Checked < p.Approved || n.Checked > s.Data.Now+5 || n.Checked < s.Data.Now-30 {
					return denied
				}
				s.change(p, "operator", "confirming")
			default:
				return denied
			}
			return nil
		}
		return denied
	})
	return state.Data, e
}

func changed(p d.Plan, r d.Report) bool {
	return p.Action == "start" && r.State == "running" || p.Action == "stop" && r.State == "stopped"
}

// The identity comes from the authenticated transport, never the report.
func (m *Manager) Poll(ctx context.Context, identity string, in d.Poll) (*d.Plan, error) {
	if in.Report.Node != identity || !in.Report.Valid() {
		return nil, denied
	}
	s, err := m.transaction(ctx, func(s *State) error {
		if in.Report.Checked > s.Data.Now+30 || in.Report.Since > s.Data.Now+30 {
			return denied
		}
		n := s.node(identity)
		if n == nil {
			if len(s.Data.Nodes) >= d.MaxNodes {
				return denied
			}
			s.Data.Nodes = append(s.Data.Nodes, d.Node{})
			n = &s.Data.Nodes[len(s.Data.Nodes)-1]
		}
		*n = d.Node{Report: in.Report, Seen: s.Data.Now}
		p := s.active(identity)
		if p == nil {
			return nil
		}
		if n.Revision != p.Revision {
			if p.Approved == 0 {
				s.change(p, "runner", "cancelled")
			} else if d.Changes(p.Action) {
				if p.Phase == "confirming" {
					s.change(p, "runner", "reconciling")
				} else if p.Phase != "rollback_pending" && p.Phase != "reconciling" {
					s.change(p, "runner", "rollback_pending")
				}
			} else {
				s.change(p, "runner", "failed")
			}
			return nil
		}
		// Store the transport heartbeat, but don't use delayed observations
		// to authorize, settle, or unlock a trial. Revision changes and
		// expiry above remain effective even with a bad service clock.
		if !n.Current(s.Data.Now) || n.Checked < p.Approved {
			return nil
		}
		if in.Last == nil || !in.Last.Matches(*p) || p.Approved == 0 {
			// An approved trial may never have been delivered. Release the
			// node only after a post-deadline observation of the original
			// state from the same revision. Do not invent a rollback receipt.
			if p.Phase == "rollback_pending" && n.Allows(p.Action) &&
				s.Data.Now >= p.Deadline && n.Checked >= p.Deadline && n.Checked <= s.Data.Now {
				s.change(p, "runner", "failed")
			}
			return nil
		}
		switch in.Last.Phase {
		case "awaiting_commit":
			if p.Phase == "approved" && changed(*p, in.Report) {
				s.change(p, "runner", "awaiting_commit")
			}
		case "completed":
			if p.Phase == "approved" && !d.Changes(p.Action) ||
				(p.Phase == "confirming" || p.Phase == "reconciling") && changed(*p, in.Report) {
				s.change(p, "runner", "completed")
			}
		case "rolled_back":
			if d.Changes(p.Action) && !changed(*p, in.Report) && n.Allows(p.Action) {
				s.change(p, "runner", "rolled_back")
			}
		case "failed":
			if p.Phase == "approved" && !d.Changes(p.Action) || d.Changes(p.Action) && n.Allows(p.Action) {
				s.change(p, "runner", "failed")
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if p := s.active(identity); p != nil && p.Live(s.Data.Now) && p.Revision == in.Report.Revision &&
		s.node(identity).Current(s.Data.Now) && in.Report.Checked >= p.Approved {
		copy := *p
		return &copy, nil
	}
	return nil, nil
}
