package androidfull

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/joinkey"
)

// A fingerprint is only used in this worker to distinguish a replacement
// page from the same page. Neither it nor the URL is sent to the UI snapshot,
// written to disk or used as a login credential.
type loginAttempt struct {
	started, opened time.Time
	submitted       time.Time
	unconfirmed     bool
	page            [sha256.Size]byte
	offered         bool
}

// Both tsnet startup and switching to an empty profile can already be
// acquiring a page. Offer an explicit fallback only if none has appeared.
const loginPrepareWait = 15 * time.Second

func (c *Client) projectLogin(v *View, page string) {
	if !c.login.submitted.IsZero() {
		v.Session = c.handle
		v.LoginStage = "keyPending"
		if c.login.unconfirmed || time.Since(c.login.submitted) >= 30*time.Second {
			v.LoginStage = "keyUnconfirmed"
		}
		return
	}
	var mark [sha256.Size]byte
	if loginURL.MatchString(page) {
		mark = sha256.Sum256([]byte(page))
		v.LoginAvailable = true
	}
	a := &c.login
	if a.started.IsZero() || (a.page != [sha256.Size]byte{} && a.page != mark) {
		*a = loginAttempt{started: time.Now()}
		c.handle = rand.Text()
	}
	a.page = mark
	v.Session = c.handle
	switch {
	case !v.LoginAvailable && time.Since(a.started) < loginPrepareWait:
		v.LoginStage = "preparing"
	case !v.LoginAvailable:
		v.LoginStage = "request"
	case a.opened.IsZero():
		v.LoginStage = "ready"
	case time.Since(a.opened) < time.Minute:
		v.LoginStage = "waiting"
	default:
		v.LoginStage = "delayed"
	}
}

// LoginPage handles a foreground gesture for the displayed login attempt.
// Opening an existing page again must never start another interactive login.
func (c *Client) LoginPage(session string) string {
	a := &c.login
	if !c.online || session == "" || session != c.handle || a.started.IsZero() || !a.submitted.IsZero() || c.ctx.Err() != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(c.ctx, 2*time.Second)
	defer cancel()
	s, err := c.engine.status(ctx)
	if err != nil || s.state != "login" {
		return ""
	}
	if a.page != [sha256.Size]byte{} && sha256.Sum256([]byte(s.login)) != a.page {
		return "" // Superseded since the gesture. Wait for a fresh snapshot.
	}
	if s.login == "" {
		if time.Since(a.started) < loginPrepareWait {
			return ""
		}
		a.started = time.Now()
		if c.engine.login(ctx) != nil {
			return ""
		}
		// StartLoginInteractive is asynchronous. Wait only on this explicit
		// gesture, and never open a browser later from a background refresh.
		poll := time.NewTicker(200 * time.Millisecond)
		defer poll.Stop()
		for s.login == "" {
			select {
			case <-ctx.Done():
				return ""
			case <-poll.C:
			}
			s, err = c.engine.status(ctx)
			if err != nil || s.state != "login" {
				return ""
			}
		}
	}
	if ctx.Err() != nil || !loginURL.MatchString(s.login) {
		return ""
	}
	a.page = sha256.Sum256([]byte(s.login))
	a.offered = true
	return s.login
}

// LoginOpened acknowledges a successful browser handoff, not approval. Only
// the local core and a successfully attached system tunnel can show connected.
func (c *Client) LoginOpened(session string) bool {
	a := &c.login
	if session == "" || session != c.handle || !a.offered || c.ctx.Err() != nil {
		return false
	}
	a.offered = false
	if a.opened.IsZero() {
		a.opened = time.Now()
	}
	return true
}

type keyEngine interface {
	submitKey(context.Context, string, []byte) error
}

// SubmitKey belongs to the same serial worker as Refresh and LoginPage.
// Invalidate all outstanding gestures before a request can reach the core.
// A returned success is not an assertion of connectivity.
func (c *Client) SubmitKey(session string, input []byte) error {
	defer clear(input)
	k, ok := c.engine.(keyEngine)
	a := &c.login
	if !ok || !c.online || !joinkey.Valid(input) || session == "" || session != c.handle ||
		a.started.IsZero() || !a.opened.IsZero() || a.offered || !a.submitted.IsZero() ||
		c.session.Self != "" || c.ctx.Err() != nil {
		return errUnavailable
	}
	ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
	defer cancel()
	s, e := c.engine.status(ctx)
	if e != nil || s.state != "login" || !s.keyLogin || ctx.Err() != nil {
		return errUnavailable
	}
	var page [sha256.Size]byte
	if s.login != "" {
		if !loginURL.MatchString(s.login) {
			return errUnavailable
		}
		page = sha256.Sum256([]byte(s.login))
	}
	if page != a.page {
		return errUnavailable
	}
	c.handle = rand.Text()
	a.submitted = time.Now()
	if k.submitKey(ctx, s.login, input) != nil {
		// A slow local response may have reached the engine. Retain no
		// input and never automatically retry or offer the old web page.
		a.unconfirmed = true
		return errUnavailable
	}
	return nil
}
