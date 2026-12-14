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
	if !a.authorize(w, r, true) {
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
	view, err := linkHistory(r.Context(), a.db, a.cfg, peer, now)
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
	peer, historyRequest := historyPath(r.URL.Path)
	if r.Method != http.MethodGet || (!historyRequest && r.URL.Path != webPrefix+"snapshot") {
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
		data, err = linkHistory(r.Context(), a.db, a.cfg, peer, now)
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
