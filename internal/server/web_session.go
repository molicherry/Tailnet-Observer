package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"sync"
	"time"
)

const (
	setupLifetime = 15 * time.Minute
	loginLifetime = 30 * time.Minute
)

type webSession struct {
	id, csrf, username string
	expires            time.Time
	viewer             bool
}

// The CLI sees only an irreversible fingerprint of the browser's random
// HttpOnly credential. Possession of a fingerprint cannot create a session.
func (s webSession) fingerprint() string {
	sum := sha256.Sum256([]byte("observer/browser/v1/" + s.id))
	return hex.EncodeToString(sum[:16])
}

func randomToken() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

type webSessions struct {
	mu   sync.Mutex
	byID map[string]webSession
}

func (ss *webSessions) get(id string, now time.Time) (webSession, bool) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	s, ok := ss.byID[id]
	if !ok || !now.Before(s.expires) {
		delete(ss.byID, id)
		return webSession{}, false
	}
	return s, true
}

func (ss *webSessions) valid(s webSession, now time.Time) bool {
	current, ok := ss.get(s.id, now)
	return ok && current == s
}

func (ss *webSessions) revoke(id string) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	delete(ss.byID, id)
}

// Never evict an authenticated session to make room for an anonymous one.
// Successful authentication rotates both the cookie and its CSRF token.
func (ss *webSessions) issue(previous, username string, now time.Time) (webSession, bool) {
	return ss.issueFor(previous, username, now, false)
}

func (ss *webSessions) issueFor(previous, username string, now time.Time, viewer bool) (webSession, bool) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.byID == nil {
		ss.byID = make(map[string]webSession)
	}
	if previous != "" {
		old, ok := ss.byID[previous]
		if !ok || !now.Before(old.expires) || old.username != "" {
			return webSession{}, false
		}
		delete(ss.byID, previous)
	}
	count := 0
	var oldest webSession
	for id, s := range ss.byID {
		if !now.Before(s.expires) {
			delete(ss.byID, id)
		} else if (s.username == "") == (username == "") {
			count++
			if oldest.id == "" || s.expires.Before(oldest.expires) {
				oldest = s
			}
		}
	}
	if count >= 32 {
		delete(ss.byID, oldest.id)
	}
	lifetime := setupLifetime
	if username != "" {
		lifetime = loginLifetime
	}
	s := webSession{id: randomToken(), csrf: randomToken(), username: username, expires: now.Add(lifetime), viewer: viewer}
	ss.byID[s.id] = s
	return s, true
}

func (a *dashboardAPI) current(r *http.Request, now time.Time) (webSession, bool) {
	cookies := r.CookiesNamed(a.cookie)
	if len(cookies) != 1 {
		return webSession{}, false
	}
	return a.sessions.get(cookies[0].Value, now)
}

func (a *dashboardAPI) setCookie(w http.ResponseWriter, s webSession, now time.Time) {
	age := int(s.expires.Sub(now) / time.Second)
	if s.id == "" {
		age = -1
	}
	http.SetCookie(w, &http.Cookie{Name: a.cookie, Value: s.id, Path: "/", MaxAge: age, HttpOnly: true,
		Secure: a.secure, SameSite: http.SameSiteStrictMode})
}

type sessionView struct {
	Viewer      bool   `json:"viewer,omitempty"`
	ReadOnly    bool   `json:"read_only,omitempty"`
	State       string `json:"state"`
	Username    string `json:"username,omitempty"`
	CSRF        string `json:"csrf"`
	Fingerprint string `json:"fingerprint,omitempty"`
	ExpiresIn   int    `json:"expires_in"`
}

func (a *dashboardAPI) session(w http.ResponseWriter, r *http.Request, now time.Time) {
	s, ok := a.current(r, now)
	if !ok {
		s, _ = a.sessions.issue("", "", now)
		a.setCookie(w, s, now)
	}
	view := sessionView{State: "authenticated", ReadOnly: a.public, Viewer: s.viewer, Username: s.username, CSRF: s.csrf, ExpiresIn: int(s.expires.Sub(now) / time.Second)}
	if s.username == "" {
		account, deadline, err := a.accounts.Account(r.Context(), s.fingerprint(), now)
		if err != nil {
			writeError(w, err)
			return
		}
		switch {
		case account.Username != "":
			view.State = "login"
		case a.public:
			http.Error(w, "account unavailable", http.StatusServiceUnavailable)
			return
		case now.Before(deadline):
			view.State = "setup"
			view.ExpiresIn = min(view.ExpiresIn, int(deadline.Sub(now)/time.Second))
		default:
			view.State = "waiting"
			view.Fingerprint = s.fingerprint()
		}
	}
	respond(w, view)
}
