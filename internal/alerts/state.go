package alerts

import (
	"errors"
	"slices"
	"strconv"
	"time"
)

var (
	ErrConflict = errors.New("alert changed")
	ErrInvalid  = errors.New("invalid private alert")
)

const (
	Capacity  = 512
	Retention = 30 * 24 * time.Hour
)

// Only versioned, enumerated evidence is durable. An unconfirmed observation
// stays open but its evidence expires. Never infer recovery from silence.
type Event struct {
	Key
	ID         string `json:"id"`
	Revision   int64  `json:"revision"`
	Opened     int64  `json:"opened"`
	Ack        int64  `json:"ack,omitempty"`
	MutedUntil int64  `json:"muted_until,omitempty"`
	Latest     Proof  `json:"latest"`
	Closed     int64  `json:"closed,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Resolution *Proof `json:"resolution,omitempty"`
}

type State struct {
	Revision   int64   `json:"revision"`
	Policy     Policy  `json:"policy"`
	EnabledFor string  `json:"enabled_for,omitempty"`
	Open       []Event `json:"open"`
	Archive    []Event `json:"archive"`
}

func Initial() State {
	return State{Revision: 1, Policy: Defaults(), Open: []Event{}, Archive: []Event{}}
}

func (s *State) Active() map[Key]Proof {
	out := make(map[Key]Proof, len(s.Open))
	for _, e := range s.Open {
		out[e.Key] = e.Latest
	}
	return out
}

func (s *State) Valid() bool {
	if s.Revision < 1 || s.Revision > 1<<53-1 || !s.Policy.Valid() || s.EnabledFor != "" && !Digest(s.EnabledFor) || len(s.Open) > Capacity || len(s.Archive) > Capacity {
		return false
	}
	seen := map[string]bool{}
	open := map[Key]bool{}
	for i, list := range [][]Event{s.Open, s.Archive} {
		for _, e := range list {
			if !e.Key.valid() || !Digest(e.ID) || seen[e.ID] || e.Opened <= 0 || e.Revision < 1 || e.Revision > 1<<53-1 ||
				!e.Latest.valid(e.Latest.Through) || e.MutedUntil < 0 || e.Ack < 0 || e.Ack != 0 && e.Ack < e.Opened {
				return false
			}
			seen[e.ID] = true
			if i == 0 {
				if e.Reason != "" || e.Closed != 0 || e.Resolution != nil || open[e.Key] {
					return false
				}
				open[e.Key] = true
			} else if e.Closed < e.Opened || e.Reason != "recovered" && e.Reason != "configured" && e.Reason != "replaced" ||
				(e.Resolution != nil) != (e.Reason == "recovered") || e.Resolution != nil && (!e.Resolution.valid(e.Closed) || e.Resolution.Through <= e.Latest.Through) {
				return false
			}
		}
	}
	return true
}

type Notice struct {
	Rule  string `json:"rule"`
	State string `json:"state"`
	Count int    `json:"count"`
}

type Result struct {
	Notices []Notice
	Limited bool
}

func (s *State) archive(events []Event) {
	if len(events) > 0 {
		s.Archive = append(events, s.Archive...)
		s.Archive = s.Archive[:min(len(s.Archive), Capacity)]
	}
}

// Apply is called inside the sidecar transaction after authorization and all
// telemetry reads. An intervening policy change invalidates the whole batch.
func (s *State) Apply(now time.Time, revision int64, checks []Check) (Result, error) {
	if s.Revision != revision {
		return Result{}, ErrConflict
	}
	stamp := now.UnixMilli()
	cutoff := now.Add(-Retention).UnixMilli()
	input := make(map[Key]Check, len(checks))
	for _, c := range checks {
		if !c.usable(stamp) {
			return Result{}, ErrInvalid
		}
		if _, dup := input[c.Key]; dup {
			return Result{}, ErrInvalid
		}
		input[c.Key] = c
	}
	r := Result{}
	add := func(rule, state string) {
		for i := range r.Notices {
			if r.Notices[i].Rule == rule && r.Notices[i].State == state {
				r.Notices[i].Count++
				return
			}
		}
		r.Notices = append(r.Notices, Notice{rule, state, 1})
	}
	s.Archive = slices.DeleteFunc(s.Archive, func(e Event) bool { return e.Closed < cutoff })
	recent := map[Key]int64{}
	for _, e := range s.Archive {
		recent[e.Key] = max(recent[e.Key], e.Closed)
	}
	var closed []Event
	open := s.Open[:0]
	for _, e := range s.Open {
		if e.Latest.Through < cutoff {
			continue
		}
		c, ok := input[e.Key]
		delete(input, e.Key)
		if ok && stamp >= e.Opened && c.Through > e.Latest.Through {
			if !c.Continue && c.replaces(c.Rule, e.Latest) {
				if stamp <= e.Opened {
					open = append(open, e)
					continue
				}
				e.Closed, e.Reason = stamp, "replaced"
				closed = append(closed, e)
				input[c.Key] = c
				continue
			}
			if !c.Trigger {
				e.Closed, e.Reason, e.Resolution = stamp, "recovered", &c.Proof
				closed = append(closed, e)
				if e.MutedUntil <= stamp && e.Ack == 0 {
					add(c.Rule, "recovered")
				}
				continue
			}
			if !c.Continue || c.Chain != "" && c.Chain == e.Latest.Chain && c.From <= e.Latest.Through {
				if c.Continue && c.Rule == Fallback {
					c.From = e.Latest.From
					c.Value = (c.Through - c.From) / 1000
				}
				e.Latest = c.Proof
			}
		}
		open = append(open, e)
	}
	s.Open = open
	s.archive(closed)
	for _, c := range checks {
		if _, ok := input[c.Key]; !ok || !c.Trigger || c.Continue || c.Through <= recent[c.Key] {
			continue
		}
		if len(s.Open) >= Capacity {
			r.Limited = true
			continue
		}
		s.Open = append(s.Open, Event{Key: c.Key, ID: Subject(c.Subject, c.Rule, strconv.FormatInt(stamp, 10)), Revision: 1, Opened: stamp, Latest: c.Proof})
		add(c.Rule, "opened")
	}
	return r, nil
}

// Commands never carry a timestamp or notification destination from the UI.
func (s *State) Act(now time.Time, id string, revision int64, action string) error {
	for i := range s.Open {
		e := &s.Open[i]
		if e.ID != id {
			continue
		}
		if e.Revision != revision || now.UnixMilli() < e.Opened {
			return ErrConflict
		}
		switch action {
		case "ack":
			if e.Ack != 0 {
				return ErrConflict
			}
			e.Ack = now.UnixMilli()
		case "mute_hour", "mute_day":
			d := time.Hour
			if action == "mute_day" {
				d *= 24
			}
			e.MutedUntil = now.Add(d).UnixMilli()
		case "unmute":
			if e.MutedUntil <= now.UnixMilli() {
				return ErrConflict
			}
			e.MutedUntil = 0
		default:
			return ErrInvalid
		}
		e.Revision++
		return nil
	}
	return ErrConflict
}

func (s *State) Configure(now time.Time, revision int64, p Policy) error {
	if !p.Valid() {
		return ErrInvalid
	}
	if s.Revision != revision {
		return ErrConflict
	}
	old := s.Policy
	var closed []Event
	open := s.Open[:0]
	for _, e := range s.Open {
		changed := e.Rule == Silence && !slices.Contains(p.Watch, e.Subject) ||
			e.Rule == Loss && old.LossPercent != p.LossPercent || e.Rule == Switches && old.SwitchCount != p.SwitchCount ||
			e.Rule == Latency && old.RTTMillis != p.RTTMillis || e.Rule == Fallback && old.DERPSeconds != p.DERPSeconds
		if changed {
			if now.UnixMilli() < e.Opened {
				return ErrConflict
			}
			e.Reason, e.Closed = "configured", now.UnixMilli()
			closed = append(closed, e)
		} else {
			open = append(open, e)
		}
	}
	s.Open = open
	s.archive(closed)
	s.Policy = p
	s.Revision++
	return nil
}
