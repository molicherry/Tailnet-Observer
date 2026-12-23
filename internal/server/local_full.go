package server

import (
	"context"
	"net/http"
	"regexp"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/storage"
)

// LocalFullInstaller can request only the single, immutable kit previously
// staged by a local administrator. No installation parameters cross this API.
type LocalFullInstaller interface {
	Inspect(context.Context) LocalFullStatus
	Prepare(context.Context, string) error
}

type LocalFullStatus struct {
	State string `json:"state"`
	Offer string `json:"offer,omitempty"`
}

var fullOffer = regexp.MustCompile(`^[0-9a-f]{32}$`)

func (a *dashboardAPI) fullStatus(ctx context.Context) LocalFullStatus {
	if a.cfg.LocalFull == nil {
		return LocalFullStatus{State: "unsupported"}
	}
	v := a.cfg.LocalFull.Inspect(ctx)
	switch v.State {
	case "unsupported", "installed", "existing", "installing", "review":
		return LocalFullStatus{State: v.State}
	case "unarmed", "ready":
		if a.cfg.HostServer {
			return LocalFullStatus{State: "existing"}
		}
		if v.State == "unarmed" {
			return LocalFullStatus{State: "unarmed"}
		}
		if fullOffer.MatchString(v.Offer) {
			return v
		}
	}
	return LocalFullStatus{State: "review"}
}

func (a *dashboardAPI) localFull(w http.ResponseWriter, r *http.Request, s webSession, now time.Time) {
	if r.Method == http.MethodGet {
		v := a.fullStatus(r.Context())
		if !a.sessions.valid(s, a.now()) {
			http.Error(w, "login required", http.StatusUnauthorized)
			return
		}
		respond(w, v)
		return
	}
	var in struct {
		Offer   string `json:"offer"`
		Current string `json:"current_password"`
	}
	if !readSettings(w, r, &in) {
		return
	}
	if !fullOffer.MatchString(in.Offer) || len(in.Current) < 12 || len(in.Current) > 512 {
		http.Error(w, "invalid local installation request", http.StatusBadRequest)
		return
	}
	if !a.passwordLimit.allow(now) {
		slowDown(w)
		return
	}
	a.asOwner(w, r, s, now, in.Current, func(storage.WebAccount) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		v := a.fullStatus(ctx)
		if v.State != "ready" || v.Offer != in.Offer {
			http.Error(w, "local installation unavailable", http.StatusConflict)
			return
		}
		if err := a.cfg.LocalFull.Prepare(ctx, v.Offer); err != nil {
			http.Error(w, "check local installation status", http.StatusServiceUnavailable)
			return
		}
		// The privileged installer has claimed the offer. Only a subsequent
		// status check can confirm successful installation.
		w.WriteHeader(http.StatusAccepted)
	})
}
