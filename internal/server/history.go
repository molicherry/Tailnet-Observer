package server

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
)

// LinkHistory is the read-only view of one direction. It contains no agent,
// session, boot, endpoint or account fields.
type LinkHistory struct {
	Source         string `json:"source"`
	Target         string `json:"target"`
	ObserverServer bool   `json:"observer_server"`
	history.Report
}

func historyBudget() webBudget { return webBudget{max: 12, period: time.Minute} }

func linkHistory(ctx context.Context, db *storage.Store, cfg PrivateConfig, peer string, now time.Time) (LinkHistory, error) {
	data, err := db.LinkHistory(ctx, cfg.Namespace, cfg.AgentID, peer, now)
	if err != nil {
		return LinkHistory{}, err
	}
	return LinkHistory{Source: cfg.Namespace.LocalNodeID, Target: peer, ObserverServer: peer == cfg.Namespace.ServerNodeID, Report: data}, nil
}

func (a *privateAPI) history(w http.ResponseWriter, r *http.Request) {
	if !a.reader(w, r) {
		return
	}
	peer := r.PathValue("peer")
	if r.Method != http.MethodGet || r.URL.RawPath != "" || r.URL.ForceQuery || !ingest.ValidID(peer) {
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
	view, err := linkHistory(r.Context(), a.db, cfg, peer, now)
	if err != nil {
		writeError(w, err)
		return
	}
	respond(w, view)
}

func historyPath(path string) (string, bool) {
	id, ok := strings.CutPrefix(path, webPrefix+"links/")
	if !ok {
		return "", false
	}
	id, ok = strings.CutSuffix(id, "/history")
	return id, ok && ingest.ValidID(id)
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
	peer, historyRequest := historyPath(path)
	if r.Method != http.MethodGet || (!historyRequest && path != webPrefix+"snapshot") {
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
	if historyRequest {
		if !a.historyLimit.allow(now) {
			slowDown(w)
			return
		}
		var cfg PrivateConfig
		cfg, err = resolveSource(r.Context(), a.cfg, agent, now)
		if err == nil {
			data, err = linkHistory(r.Context(), a.db, cfg, peer, now)
		}
	} else if agent != "" {
		data, err = sourceSnapshot(r.Context(), a.db, a.cfg, agent, a.now, true)
	} else {
		data, err = a.snapshot(r.Context())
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
