package server

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/molicherry/Tailnet-Observer/internal/storage"
)

// storageReading is a point-in-time copy. Settings never cause a database checkpoint.
type storageReading struct {
	storage.DiskHealth
	ReadAt int64 `json:"read_at"`
}

type settingsView struct {
	Storage        storageReading `json:"storage"`
	HostCollection bool           `json:"host_collection,omitempty"`
	ReceiverMode   string         `json:"receiver_mode"`
	Seconds        int            `json:"report_seconds"`
	Readers        []string       `json:"readers"`
	Sessions       int            `json:"sessions"`
}

func (ss *webSessions) count(username string, now time.Time) int {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	n := 0
	for _, s := range ss.byID {
		if username == s.username && now.Before(s.expires) {
			n++
		}
	}
	return n
}

func (ss *webSessions) invalidate(username, keep string) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	for id, s := range ss.byID {
		if id != keep && s.username == username {
			delete(ss.byID, id)
		}
	}
}

func (a *dashboardAPI) settings(w http.ResponseWriter, r *http.Request, now time.Time) {
	s, ok := a.current(r, now)
	if !ok || s.username == "" {
		http.Error(w, "login required", http.StatusUnauthorized)
		return
	}
	if a.public || s.viewer || r.Method == http.MethodPost && !csrfOK(r, s) {
		http.Error(w, "admin required", http.StatusForbidden)
		return
	}
	if r.URL.Path == webPrefix+"alerts" {
		a.privateAlerts(w, r, s, now)
		return
	}
	if r.URL.Path == webPrefix+"derp-usage" {
		a.setRelayBudget(w, r, s)
		return
	}
	if r.URL.Path == webPrefix+"derp" {
		a.privateDERP(w, r, now)
		return
	}
	if r.URL.Path == webPrefix+"local-full" {
		a.localFull(w, r, s, now)
		return
	}
	if r.URL.Path == webPrefix+"host-collector" {
		a.hostCollector(w, r, s, now)
		return
	}
	if r.Method == http.MethodPost {
		if r.URL.Path == webPrefix+"accounts" {
			a.manageAccount(w, r, s, now)
			return
		}
		var change struct {
			Before int `json:"previous_seconds"`
			After  int `json:"report_seconds"`
		}
		if !readSettings(w, r, &change) {
			return
		}
		if !a.sessions.valid(s, a.now()) {
			http.Error(w, "login required", http.StatusUnauthorized)
			return
		}
		if err := a.accounts.SetReportSeconds(r.Context(), change.Before, change.After); err != nil {
			settingsError(w, err)
			return
		}
	}
	n, err := a.accounts.ReportSeconds(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	names, err := a.accounts.Readers(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	if !a.sessions.valid(s, a.now()) {
		http.Error(w, "login required", http.StatusUnauthorized)
		return
	}
	health := a.db.DiskHealth()
	respond(w, settingsView{Storage: storageReading{DiskHealth: health, ReadAt: a.now().Unix()}, ReceiverMode: a.cfg.receiverMode(), HostCollection: a.cfg.localEnabled(), Seconds: n, Readers: names, Sessions: a.sessions.count(s.username, a.now())})
}

func readSettings(w http.ResponseWriter, r *http.Request, dest any) bool {
	raw, ok := readJSON(w, r, 4096, false)
	if !ok {
		return false
	}
	defer clear(raw)
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if !utf8.Valid(raw) || dec.Decode(dest) != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return false
	}
	return true
}

func settingsError(w http.ResponseWriter, err error) {
	if errors.Is(err, storage.ErrWebDenied) {
		http.Error(w, "settings conflict", http.StatusConflict)
		return
	}
	writeError(w, err)
}

type accountChange struct {
	Action   string `json:"action"`
	Username string `json:"username"`
	Current  string `json:"current_password"`
	New      string `json:"new_password"`
}

func (c accountChange) valid() bool {
	if len(c.Current) < 12 || len(c.Current) > 512 {
		return false
	}
	switch c.Action {
	case "owner", "create", "reset":
		return c.New != c.Current && (passwordForm{c.Username, c.New}).valid()
	case "delete":
		return loginName.MatchString(c.Username) && c.New == ""
	case "signout":
		return c.Username == "" && c.New == ""
	default:
		return false
	}
}

func (a *dashboardAPI) manageAccount(w http.ResponseWriter, r *http.Request, s webSession, now time.Time) {
	if !a.passwordLimit.allow(now) {
		slowDown(w)
		return
	}
	var change accountChange
	if !readSettings(w, r, &change) {
		return
	}
	if !change.valid() {
		http.Error(w, "invalid account change", http.StatusBadRequest)
		return
	}
	a.asOwner(w, r, s, now, change.Current, func(user storage.WebAccount) {
		a.applyAccount(w, r, s, user, change, now)
	})
}

// Serialize reauthentication and the authorized operation against login and
// password rotation. Requests from a retired session cannot start new work.
func (a *dashboardAPI) asOwner(w http.ResponseWriter, r *http.Request, s webSession, now time.Time, current string, apply func(storage.WebAccount)) {
	select {
	case a.passwordBusy <- struct{}{}:
		defer func() { <-a.passwordBusy }()
	default:
		slowDown(w)
		return
	}
	user, _, err := a.accounts.Account(r.Context(), "", now)
	if err != nil {
		writeError(w, err)
		return
	}
	if user.Username == "" || user.Username != s.username {
		http.Error(w, "admin required", http.StatusForbidden)
		return
	}
	actual := passwordHash(current, user.Salt)
	match := subtle.ConstantTimeCompare(actual, user.Hash)
	clear(actual)
	if match != 1 {
		http.Error(w, "account verification failed", http.StatusUnprocessableEntity)
		return
	}
	if !a.sessions.valid(s, a.now()) {
		http.Error(w, "login required", http.StatusUnauthorized)
		return
	}
	apply(user)
}

func (a *dashboardAPI) applyAccount(w http.ResponseWriter, r *http.Request, s webSession, user storage.WebAccount, change accountChange, now time.Time) {
	candidate := storage.WebAccount{Username: change.Username}
	if change.New != "" {
		candidate.Salt = make([]byte, 16)
		rand.Read(candidate.Salt)
		candidate.Hash = passwordHash(change.New, candidate.Salt)
		defer clear(candidate.Hash)
	}
	if !a.sessions.valid(s, a.now()) {
		http.Error(w, "login required", http.StatusUnauthorized)
		return
	}
	if change.Action == "signout" {
		a.sessions.invalidate(s.username, s.id)
	} else {
		if err := a.accounts.ManageAccount(r.Context(), user, change.Action, candidate); err != nil {
			settingsError(w, err)
			return
		}
		if change.Action == "owner" {
			a.sessions.invalidate(s.username, "")
			a.setCookie(w, webSession{}, now)
		} else {
			a.sessions.invalidate(candidate.Username, "")
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
