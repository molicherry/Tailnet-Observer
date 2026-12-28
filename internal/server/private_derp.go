package server

import (
	"context"
	"net/http"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/derpipc"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

// DERPConsole deliberately has no method for decisions or runner commands.
type DERPConsole func(context.Context, *d.Draft) (d.Overview, error)

func LocalDERP(ctx context.Context, draft *d.Draft) (d.Overview, error) {
	var v d.Overview
	if draft != nil && !draft.Valid() {
		return v, derpipc.ErrDenied
	}
	q := struct {
		Draft *d.Draft `json:"draft,omitempty"`
	}{draft}
	if err := derpipc.Call(ctx, derpipc.ServerSocket, q, &v); err != nil || !v.Valid() {
		return d.Overview{}, derpipc.ErrDenied
	}
	return v, nil
}

func (a *dashboardAPI) privateDERP(w http.ResponseWriter, r *http.Request, now time.Time) {
	s, ok := a.current(r, now)
	if !ok || s.username == "" || a.public || s.viewer || r.Method == http.MethodPost && !csrfOK(r, s) {
		http.Error(w, "private administrator required", http.StatusForbidden)
		return
	}
	var draft *d.Draft
	if r.Method == http.MethodPost {
		draft = &d.Draft{}
		if !readSettings(w, r, draft) {
			return
		}
		if !draft.Valid() {
			http.Error(w, "invalid relay draft", http.StatusBadRequest)
			return
		}
	}
	type reply struct {
		Status string                `json:"status"`
		Data   *d.Overview           `json:"data,omitempty"`
		Usage  *[]storage.RelayMonth `json:"usage,omitempty"`
	}
	if !a.sessions.valid(s, a.now()) {
		http.Error(w, "login required", http.StatusUnauthorized)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2500*time.Millisecond)
	defer cancel()
	var view d.Overview
	var err error
	if a.cfg.DERP != nil {
		view, err = a.cfg.DERP(ctx, draft)
	} else {
		err = derpipc.ErrDenied
	}
	if !a.sessions.valid(s, a.now()) {
		http.Error(w, "login required", http.StatusUnauthorized)
		return
	}
	if err != nil || !view.Valid() {
		if draft != nil {
			http.Error(w, "refresh relay state before retrying", http.StatusConflict)
			return
		}
		respond(w, reply{Status: "unavailable"})
		return
	}
	result := reply{Status: "ready", Data: &view}
	// A stale or failed meter cannot block a view or change a draft result.
	if draft == nil && a.cfg.RelayUsage != nil {
		if months, readErr := a.cfg.RelayUsage.Months(ctx, view); readErr == nil {
			result.Usage = &months
		}
	}
	if !a.sessions.valid(s, a.now()) {
		http.Error(w, "login required", http.StatusUnauthorized)
		return
	}
	respond(w, result)
}
