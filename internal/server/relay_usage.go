package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/storage"
)

const relayObservationPeriod = 20 * time.Second

// MonitorRelayUsage reads the existing local manager view, without a draft.
// An optional manager being offline is ordinary in server-only installations.
// The next valid sample must pass the same continuity tests as any other.
func MonitorRelayUsage(ctx context.Context, source DERPConsole, store *storage.RelayUsage, failed func(), center ...*AlertCenter) {
	ticker := time.NewTicker(relayObservationPeriod)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := observeRelayUsage(ctx, source, store, center...); err != nil && ctx.Err() == nil && failed != nil {
			failed()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func observeRelayUsage(parent context.Context, source DERPConsole, store *storage.RelayUsage, center ...*AlertCenter) error {
	ctx, stop := context.WithTimeout(parent, 3*time.Second)
	defer stop()
	o, err := source(ctx, nil)
	if err != nil {
		// The dashboard reports Manager unavailable separately. Do not turn a
		// failed read into an empty or fabricated observation.
		return nil
	}
	if !o.Valid() {
		return storage.ErrInvalid
	}
	var months []storage.RelayMonth
	if store != nil {
		err = store.Observe(ctx, o)
		if err == nil && len(center) == 1 && center[0] != nil {
			months, err = store.Months(ctx, o)
		}
	}
	if len(center) == 1 && center[0] != nil {
		if err != nil {
			months = nil
		}
		center[0].observeRelays(o, months, time.Now().UTC())
	}
	return err
}

// Only the private settings route calls this method. Zero is a valid budget
// (off), expected version and UTC offset, so missing values must stay missing.
func (a *dashboardAPI) setRelayBudget(w http.ResponseWriter, r *http.Request, s webSession) {
	if a.public || s.viewer || s.username == "" || r.Method != http.MethodPost || !csrfOK(r, s) {
		http.Error(w, "admin required", http.StatusForbidden)
		return
	}
	if a.cfg.RelayUsage == nil || a.cfg.DERP == nil {
		http.Error(w, "meter unavailable", http.StatusServiceUnavailable)
		return
	}
	var req struct {
		Node     string `json:"node"`
		Revision string `json:"revision"`
		Version  *int64 `json:"version"`
		Budget   struct {
			Limit     *int64 `json:"limit_gib"`
			Direction string `json:"direction"`
			Day       int    `json:"cycle_day"`
			Offset    *int   `json:"offset_minutes"`
		} `json:"budget"`
	}
	if !readSettings(w, r, &req) {
		return
	}
	if req.Version == nil || req.Budget.Limit == nil || req.Budget.Offset == nil {
		http.Error(w, "incomplete budget", http.StatusBadRequest)
		return
	}
	change := storage.BudgetChange{Node: req.Node, Revision: req.Revision, Version: *req.Version,
		Budget: storage.RelayBudget{LimitGiB: *req.Budget.Limit, Direction: req.Budget.Direction, CycleDay: req.Budget.Day, Offset: *req.Budget.Offset}}
	if !change.Valid() {
		http.Error(w, "invalid budget", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2500*time.Millisecond)
	defer cancel()
	current, err := a.cfg.DERP(ctx, nil)
	if !a.sessions.valid(s, a.now()) {
		http.Error(w, "login required", http.StatusUnauthorized)
		return
	}
	if err != nil || !current.Valid() {
		http.Error(w, "relay view unavailable", http.StatusServiceUnavailable)
		return
	}
	if err := a.cfg.RelayUsage.SetBudget(ctx, current, change); err != nil {
		if errors.Is(err, storage.ErrRelayChanged) {
			http.Error(w, "refresh budget and retry", http.StatusConflict)
		} else {
			writeError(w, err)
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
