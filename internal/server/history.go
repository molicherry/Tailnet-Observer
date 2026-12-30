package server

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/diagnostics"
	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// LinkHistory is the read-only view of one direction. It contains no agent,
// session, boot, endpoint or account fields.
type LinkHistory struct {
	Source         string               `json:"source"`
	Target         string               `json:"target"`
	ObserverServer bool                 `json:"observer_server"`
	Purpose        string               `json:"traffic_purpose,omitempty"`
	Finding        *diagnostics.Finding `json:"finding,omitempty"`
	history.Report
}

func (v *LinkHistory) omitRelays() {
	if v.Traffic != nil {
		for i := range v.Traffic.Events {
			event := &v.Traffic.Events[i]
			event.PreviousRelay, event.CurrentRelay = "", ""
		}
	}
}

func historyBudget() webBudget { return webBudget{max: 12, period: time.Minute} }

// Accept canonical paths only. URLs have no query string and never include
// a credential. The server clock bounds all relative and custom ranges.
func historyBounds(now time.Time, window string) (time.Time, time.Time, bool) {
	switch window {
	case "":
		return now.Add(-history.Window), now, true
	case "7d":
		return now.Add(-history.Week), now, true
	}
	raw, ok := strings.CutPrefix(window, "range/")
	a, b, found := strings.Cut(raw, "/")
	if !ok || !found || len(a) > 11 || len(b) > 11 {
		return time.Time{}, time.Time{}, false
	}
	first, e1 := strconv.ParseInt(a, 10, 64)
	last, e2 := strconv.ParseInt(b, 10, 64)
	if e1 != nil || e2 != nil || strconv.FormatInt(first, 10) != a || strconv.FormatInt(last, 10) != b ||
		first <= 0 || last <= first || first%3600 != 0 || last%3600 != 0 {
		return time.Time{}, time.Time{}, false
	}
	start, end := time.Unix(first, 0).UTC(), time.Unix(last, 0).UTC()
	return start, end, !end.After(now) && end.Sub(start) <= history.Retention && !start.Before(now.Add(-history.Retention).Truncate(time.Hour))
}

func rangedHistory(ctx context.Context, db *storage.Store, cfg PrivateConfig, peer string, now time.Time, window string) (LinkHistory, error) {
	start, end, ok := historyBounds(now, window)
	if !ok {
		return LinkHistory{}, storage.ErrLinkUnavailable
	}
	data, err := db.HistoryRange(ctx, cfg.Namespace, cfg.AgentID, peer, start, end, now)
	if err != nil {
		return LinkHistory{}, err
	}
	out := LinkHistory{Source: cfg.Namespace.LocalNodeID, Target: peer, ObserverServer: peer == cfg.Namespace.ServerNodeID, Report: data}
	out.Purpose = cfg.trafficPurpose(peer)
	out.Finding = diagnostics.RepeatedFallback(out.Source, out.Target, out.Purpose != "business", data)
	return out, nil
}

func (a *privateAPI) history(w http.ResponseWriter, r *http.Request) {
	if !a.reader(w, r) {
		return
	}
	peer := r.PathValue("peer")
	if r.Method != http.MethodGet || r.URL.RawPath != "" || r.URL.ForceQuery || !ingest.ValidID(peer) || strings.HasSuffix(r.URL.Path, "/") {
		http.NotFound(w, r)
		return
	}
	now := time.Now()
	if !a.historyLimit.allow(now) {
		slowDown(w)
		return
	}
	cfg, err := resolveSource(r.Context(), a.cfg, r.PathValue("agent"), now)
	if err != nil {
		writeError(w, err)
		return
	}
	view, err := rangedHistory(r.Context(), a.db, cfg, peer, now, r.PathValue("window"))
	if err != nil {
		writeError(w, err)
		return
	}
	if !singleHeader(r, protocol.RelaysHeader, "1") {
		view.omitRelays()
	}
	respond(w, view)
}

func historyPath(path string, now time.Time) (string, string, bool) {
	id, ok := strings.CutPrefix(path, webPrefix+"links/")
	if !ok || strings.HasSuffix(path, "/") {
		return "", "", false
	}
	id, tail, found := strings.Cut(id, "/")
	route, window, _ := strings.Cut(tail, "/")
	_, _, valid := historyBounds(now, window)
	return id, window, found && route == "history" && valid && ingest.ValidID(id)
}

// Only the private browser API for an active core grant can compare. Use
// canonical paths to share the existing read budget without accepting query
// strings or arbitrary time zones.
func relayComparisonPath(path string, now time.Time) (peer string, cut int64, hours int, ok bool) {
	rest, found := strings.CutPrefix(path, webPrefix+"links/")
	id, rest, split := strings.Cut(rest, "/history/compare/")
	a, b, pair := strings.Cut(rest, "/")
	if !found || !split || !pair || !ingest.ValidID(id) || len(a) > 11 || len(b) > 2 {
		return "", 0, 0, false
	}
	sec, e1 := strconv.ParseInt(a, 10, 64)
	n, e2 := strconv.Atoi(b)
	if e1 != nil || e2 != nil || strconv.FormatInt(sec, 10) != a || strconv.Itoa(n) != b ||
		!storage.ValidRelayRange(sec, n, now) {
		return "", 0, 0, false
	}
	return id, sec, n, true
}

// Check the browser session again on completion. A different tab may log
// out during a database read, or the session may expire.
func (a *dashboardAPI) read(w http.ResponseWriter, r *http.Request, now time.Time) {
	path, agent := r.URL.Path, ""
	if rest, ok := strings.CutPrefix(path, webPrefix+"collectors/"); ok {
		id, route, found := strings.Cut(rest, "/")
		if !found || a.cfg.Collectors == nil || !ingest.ValidID(id) {
			http.NotFound(w, r)
			return
		}
		path, agent = webPrefix+route, id
	}
	peer, window, historyRequest := historyPath(path, now)
	other, cut, hours, comparison := relayComparisonPath(path, now)
	comparison = comparison && !a.public && ingest.CoreCollector(agent)
	topology := !a.public && r.URL.Path == webPrefix+"topology"
	events := !a.public && r.URL.Path == webPrefix+"events"
	receipts := !a.public && a.cfg.Collectors != nil && path == webPrefix+"receipts"
	if r.Method != http.MethodGet || (!comparison && !historyRequest && !topology && !events && !receipts && path != webPrefix+"snapshot") {
		http.NotFound(w, r)
		return
	}
	session, ok := a.current(r, now)
	if !ok || session.username == "" {
		http.Error(w, "login required", http.StatusUnauthorized)
		return
	}
	var data any
	var err error
	if receipts && session.viewer {
		http.Error(w, "administrator required", http.StatusForbidden)
		return
	}
	if historyRequest || comparison || receipts {
		if !a.historyLimit.allow(now) {
			slowDown(w)
			return
		}
		var cfg PrivateConfig
		cfg, err = resolveSource(r.Context(), a.cfg, agent, now)
		if err == nil && receipts {
			data, err = a.db.RecentDeliveries(r.Context(), cfg.Namespace, cfg.AgentID, now)
			if err == nil {
				var fresh PrivateConfig
				fresh, err = resolveSource(r.Context(), a.cfg, agent, a.now())
				if err == nil && (fresh.AgentID != cfg.AgentID || fresh.Namespace.Key() != cfg.Namespace.Key()) {
					err = storage.ErrLinkUnavailable
				}
			}
		} else if err == nil && comparison {
			if cfg.trafficPurpose(other) != "business" {
				err = storage.ErrLinkUnavailable
			} else {
				data, err = a.db.CompareRelay(r.Context(), cfg.Namespace, cfg.AgentID, other, cut, hours, now)
				// The grant may have changed while loading a long window.
				if err == nil {
					var fresh PrivateConfig
					fresh, err = resolveSource(r.Context(), a.cfg, agent, a.now())
					if err == nil && fresh.Namespace.Key() != cfg.Namespace.Key() {
						err = storage.ErrLinkUnavailable
					}
				}
			}
		} else if err == nil {
			var h LinkHistory
			h, err = rangedHistory(r.Context(), a.db, cfg, peer, now, window)
			if a.public {
				h.omitRelays()
			}
			data = h
		}
	} else if topology || events {
		if !a.topologyRead.TryLock() {
			http.Error(w, "topology busy", http.StatusServiceUnavailable)
			return
		}
		defer a.topologyRead.Unlock()
		data, err = a.networkView(r.Context(), events)
	} else {
		var v dashboardView
		v, err = sourceSnapshotWithRelays(r.Context(), a.db, a.cfg, agent, a.now, !a.public && !session.viewer, !a.public)
		// Include a private overview in the same request budget as its
		// snapshot. A busy topology read must never hide the local view.
		if err == nil && !a.public && singleHeader(r, "X-Observer-Overview", "1") && a.topologyRead.TryLock() {
			defer a.topologyRead.Unlock()
			var graph networkTopology
			graph, err = a.topology(r.Context())
			if err == nil {
				v.Overview = &graph
			}
		} else if err == nil && !a.public && singleHeader(r, "X-Observer-Diagnostics", "1") && a.topologyRead.TryLock() {
			defer a.topologyRead.Unlock()
			err = a.addCorrelations(r.Context(), &v, agent, !session.viewer)
		}
		data = v
	}
	if !a.sessions.valid(session, a.now()) {
		http.Error(w, "login required", http.StatusUnauthorized)
		return
	}
	if err != nil {
		writeError(w, err)
		return
	}
	respond(w, data)
}
