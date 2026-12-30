package server

import (
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/alerts"
)

type alertRow struct {
	alerts.Event
	Name alertName `json:"name"`
}

type deliveryStatus struct {
	Host        string `json:"host,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Enabled     bool   `json:"enabled"`
	Changed     bool   `json:"changed"`
	Last        string `json:"last,omitempty"`
	At          int64  `json:"at,omitempty"`
}

type alertView struct {
	Managed  bool           `json:"managed"`
	Version  string         `json:"version"`
	Now      int64          `json:"now"`
	Last     int64          `json:"last"`
	Limited  bool           `json:"limited"`
	Revision int64          `json:"revision"`
	Policy   alerts.Policy  `json:"policy"`
	Delivery deliveryStatus `json:"delivery"`
	Sources  []alertName    `json:"sources"`
	Events   []alertRow     `json:"events"`
}

func (c *AlertCenter) project(s alerts.State, scan alertScan, now time.Time) alertView {
	v := alertView{Managed: c.cfg.Collectors != nil, Version: alerts.Version, Now: now.UnixMilli(), Revision: s.Revision, Policy: s.Policy, Sources: append([]alertName{}, scan.sources...), Events: []alertRow{}}
	v.Policy.Watch = []string{}
	for _, n := range v.Sources {
		if slices.Contains(s.Policy.Watch, n.Subject) {
			v.Policy.Watch = append(v.Policy.Watch, n.Subject)
		}
	}
	slices.Sort(v.Policy.Watch)
	d := deliveryStatus{Host: c.hook.Host(), Fingerprint: c.hook.Fingerprint()}
	d.Enabled = s.EnabledFor != "" && s.EnabledFor == d.Fingerprint
	d.Changed = s.EnabledFor != "" && !d.Enabled
	c.mu.Lock()
	v.Last, v.Limited = c.last, c.limited
	if d.Enabled && d.Fingerprint == c.deliveredFor {
		d.At, d.Last = c.deliveredAt, c.delivery
	}
	c.mu.Unlock()
	v.Delivery = d
	cutoff := now.Add(-alerts.Retention).UnixMilli()
	for _, list := range [][]alerts.Event{s.Open, s.Archive} {
		for _, e := range list {
			if name, ok := scan.names[e.Subject]; ok && max(e.Latest.Through, e.Closed) >= cutoff {
				e.Latest.Chain = ""
				if e.Resolution != nil {
					proof := *e.Resolution
					proof.Chain = ""
					e.Resolution = &proof
				}
				v.Events = append(v.Events, alertRow{Event: e, Name: name})
			}
		}
	}
	return v
}

type alertCommand struct {
	Action      string         `json:"action"`
	ID          string         `json:"id,omitempty"`
	Revision    int64          `json:"revision"`
	Policy      *alerts.Policy `json:"policy,omitempty"`
	Fingerprint string         `json:"fingerprint,omitempty"`
}

func (c *AlertCenter) apply(now time.Time, s *alerts.State, scan alertScan, cmd alertCommand) error {
	switch cmd.Action {
	case "policy":
		if cmd.Policy == nil || cmd.Fingerprint != "" || cmd.ID != "" {
			return alerts.ErrInvalid
		}
		for _, id := range cmd.Policy.Watch {
			if !slices.ContainsFunc(scan.sources, func(a alertName) bool { return a.Subject == id }) {
				return alerts.ErrConflict
			}
		}
		return s.Configure(now, cmd.Revision, *cmd.Policy)
	case "enable_hook", "disable_hook":
		if cmd.ID != "" || cmd.Policy != nil {
			return alerts.ErrInvalid
		}
		if s.Revision != cmd.Revision {
			return alerts.ErrConflict
		}
		if cmd.Action == "enable_hook" {
			if c.hook == nil || cmd.Fingerprint != c.hook.Fingerprint() || s.EnabledFor == cmd.Fingerprint {
				return alerts.ErrConflict
			}
			s.EnabledFor = cmd.Fingerprint
		} else {
			if cmd.Fingerprint != "" || s.EnabledFor == "" {
				return alerts.ErrConflict
			}
			s.EnabledFor = ""
		}
		s.Revision++
		return nil
	case "ack", "mute_hour", "mute_day", "unmute":
		if cmd.Policy != nil || cmd.Fingerprint != "" || !alerts.Digest(cmd.ID) {
			return alerts.ErrInvalid
		}
		for _, e := range s.Open {
			if _, ok := scan.names[e.Subject]; ok && e.ID == cmd.ID && e.Latest.Through >= now.Add(-alerts.Retention).UnixMilli() {
				return s.Act(now, cmd.ID, cmd.Revision, cmd.Action)
			}
		}
		return alerts.ErrConflict
	}
	return alerts.ErrInvalid
}

// Only settings calls this handler. Preserve device, role, session and CSRF
// checks even when the supplied object is stale or the sidecar is unavailable.
func (a *dashboardAPI) privateAlerts(w http.ResponseWriter, r *http.Request, s webSession, now time.Time) {
	if a.public || s.viewer || s.username == "" || r.Method == http.MethodPost && !csrfOK(r, s) {
		http.Error(w, "admin required", http.StatusForbidden)
		return
	}
	c := a.cfg.Alerts
	if c == nil || c.db != a.db || c.scope != WebScope(a.cfg) {
		http.Error(w, "alerts unavailable", http.StatusServiceUnavailable)
		return
	}
	var cmd alertCommand
	if r.Method == http.MethodPost && !readSettings(w, r, &cmd) {
		return
	}
	ctx := r.Context()
	state, err := c.log.Read(ctx)
	if err != nil {
		http.Error(w, "alerts unavailable", http.StatusServiceUnavailable)
		return
	}
	scan, err := c.scan(ctx, &state, now, false)
	if err != nil || !c.unchanged(ctx, a.now(), scan.writers) {
		http.Error(w, "refresh alerts", http.StatusConflict)
		return
	}
	if !a.sessions.valid(s, a.now()) {
		http.Error(w, "login required", http.StatusUnauthorized)
		return
	}
	if r.Method == http.MethodGet {
		respond(w, c.project(state, scan, a.now()))
		return
	}
	err = c.log.Change(ctx, func(state *alerts.State) error {
		if !a.sessions.valid(s, a.now()) {
			return alerts.ErrConflict
		}
		return c.apply(a.now(), state, scan, cmd)
	})
	switch {
	case errors.Is(err, alerts.ErrConflict):
		http.Error(w, "refresh alerts", http.StatusConflict)
	case errors.Is(err, alerts.ErrInvalid):
		http.Error(w, "invalid alert action", http.StatusBadRequest)
	case err != nil:
		http.Error(w, "alerts unavailable", http.StatusServiceUnavailable)
	default:
		if cmd.Action == "disable_hook" || cmd.Action == "enable_hook" {
			c.mu.Lock()
			c.deliveredFor, c.deliveredAt, c.delivery = "", 0, ""
			c.mu.Unlock()
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
