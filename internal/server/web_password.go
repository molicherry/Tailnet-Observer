package server

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"golang.org/x/crypto/argon2"
)

var loginName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{2,31}$`)

type passwordForm struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (f passwordForm) valid() bool {
	n := utf8.RuneCountInString(f.Password)
	return loginName.MatchString(f.Username) && n >= 12 && n <= 128 && strings.TrimSpace(f.Password) != "" &&
		!strings.ContainsRune(f.Password, utf8.RuneError)
}

// The fixed parameters are part of the dedicated web_account v1 format.
func passwordHash(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, 3, 32*1024, 1, 32)
}

func csrfOK(r *http.Request, s webSession) bool {
	tokens := r.Header.Values("X-CSRF-Token")
	return len(tokens) == 1 && s.csrf != "" && subtle.ConstantTimeCompare([]byte(s.csrf), []byte(tokens[0])) == 1
}

func (a *dashboardAPI) authenticate(w http.ResponseWriter, r *http.Request, now time.Time) {
	s, ok := a.current(r, now)
	if !ok {
		http.Error(w, "session required", http.StatusUnauthorized)
		return
	}
	if !csrfOK(r, s) {
		http.Error(w, "csrf rejected", http.StatusForbidden)
		return
	}
	if r.URL.Path == webPrefix+"logout" {
		a.sessions.revoke(s.id)
		a.setCookie(w, webSession{}, now)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if s.username != "" {
		http.Error(w, "already signed in", http.StatusConflict)
		return
	}
	if !a.passwordLimit.allow(now) {
		slowDown(w)
		return
	}
	raw, ok := readJSON(w, r, 2048, false)
	if !ok {
		return
	}
	defer clear(raw)
	var form passwordForm
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if !utf8.Valid(raw) || dec.Decode(&form) != nil || dec.Decode(new(json.RawMessage)) != io.EOF || !form.valid() {
		http.Error(w, "invalid credentials format", http.StatusBadRequest)
		return
	}
	select {
	case a.passwordBusy <- struct{}{}:
		defer func() { <-a.passwordBusy }()
	default:
		slowDown(w)
		return
	}
	ctx := r.Context()
	user, deadline, err := a.accounts.Account(ctx, s.fingerprint(), a.now())
	if err != nil {
		writeError(w, err)
		return
	}
	var viewer bool
	if r.URL.Path == webPrefix+"setup" {
		if a.public || !a.now().Before(deadline) || user.Username != "" {
			http.Error(w, "setup unavailable", http.StatusForbidden)
			return
		}
		user.Username = form.Username
		user.Salt = make([]byte, 16)
		rand.Read(user.Salt)
		user.Hash = passwordHash(form.Password, user.Salt)
		if !a.sessions.valid(s, a.now()) {
			http.Error(w, "session expired", http.StatusUnauthorized)
			return
		}
		err := a.accounts.ClaimBrowser(ctx, s.fingerprint(), a.now(), user)
		if errors.Is(err, storage.ErrWebDenied) {
			http.Error(w, "setup unavailable", http.StatusForbidden)
			return
		}
		if err != nil {
			writeError(w, err)
			return
		}
	} else {
		if user.Username == "" {
			http.Error(w, "login failed", http.StatusUnauthorized)
			return
		}
		if !a.public {
			user, viewer, err = a.accounts.LoginRecord(ctx, user, form.Username)
			if err != nil {
				writeError(w, err)
				return
			}
		}
		actual := passwordHash(form.Password, user.Salt)
		match := subtle.ConstantTimeCompare(actual, user.Hash) & subtle.ConstantTimeCompare([]byte(form.Username), []byte(user.Username))
		clear(actual)
		if match != 1 {
			http.Error(w, "login failed", http.StatusUnauthorized)
			return
		}
	}
	if ctx.Err() != nil {
		return
	}
	now = a.now()
	next, ok := a.sessions.issueFor(s.id, user.Username, now, viewer)
	if !ok {
		http.Error(w, "session expired", http.StatusUnauthorized)
		return
	}
	a.setCookie(w, next, now)
	respond(w, sessionView{State: "authenticated", ReadOnly: a.public, Viewer: viewer, Username: next.username, CSRF: next.csrf, ExpiresIn: int(loginLifetime / time.Second)})
}
