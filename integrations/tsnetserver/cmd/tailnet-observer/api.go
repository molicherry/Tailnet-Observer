package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/enroll"
	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/fullpath"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
)

// This transport accepts only known upstream operations on the already
// identified socket. A redirect must never result in another HTTP request.
type localOnly struct{ inner http.RoundTripper }

func (t localOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	u := r.URL
	if u == nil || u.Scheme != "http" || u.Host != "local-tailscaled.sock" || u.User != nil || u.Opaque != "" || u.Fragment != "" || u.RawPath != "" || r.Host != "" && r.Host != u.Host {
		return nil, errCore
	}
	switch r.Method + " " + u.RequestURI() {
	case "GET /localapi/v0/observer/path":
	case "POST /localapi/v0/observer/path":
		if !fullpath.IsWrite(r) {
			return nil, errCore
		}
	case "GET /localapi/v0/observer/full":
		if r.Header.Get(full.PassiveHeader) != "1" {
			return nil, errCore
		}
	case "GET /localapi/v0/status", "GET /localapi/v0/prefs", "PATCH /localapi/v0/prefs", "GET /localapi/v0/watch-ipn-bus?mask=0", "POST /localapi/v0/login-interactive", "POST /localapi/v0/logout":
	case "POST /localapi/v0/start":
		if !enroll.StartRequest(r.Context()) {
			return nil, errCore
		}
	default:
		return nil, errCore
	}
	res, e := t.inner.RoundTrip(r)
	if e != nil {
		return nil, errCore
	}
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		return nil, errors.Join(errCore, res.Body.Close())
	}
	return res, nil
}
func localClient(dial func(context.Context, string, string) (net.Conn, error)) *local.Client {
	return &local.Client{UseSocketOnly: true, OmitAuth: true, Transport: localOnly{&http.Transport{
		DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 16 << 10, DialContext: dial,
	}}}
}

func login(ctx context.Context, lc *local.Client, private io.Writer) (err error) {
	if private == nil {
		return errAuth
	}
	w, err := lc.WatchIPNBus(ctx, 0)
	if err != nil {
		return errCore
	}
	defer func() {
		if w.Close() != nil {
			err = errCore
		}
	}()
	if lc.StartLoginInteractive(ctx) != nil {
		return errCore
	}
	for ctx.Err() == nil {
		n, e := w.Next()
		if e != nil || n.ErrMessage != nil {
			return errCore
		}
		if n.BrowseToURL == nil {
			continue
		}
		if !officialURL.MatchString(*n.BrowseToURL) || ctx.Err() != nil {
			return errCore
		}
		if _, err = io.WriteString(private, *n.BrowseToURL+"\n"); err != nil {
			return errCore
		}
		return nil
	}
	return errCore
}

func view(ctx context.Context, lc *local.Client, needPrefs bool) (snapshot, *ipnstate.Status, *ipn.Prefs, error) {
	st, err := lc.Status(ctx)
	if err != nil {
		return snapshot{}, nil, nil, errCore
	}
	p, err := lc.GetPrefs(ctx)
	if err != nil {
		if needPrefs {
			return snapshot{}, nil, nil, errCore
		}
		p = nil
	}
	v, err := summarize(st, p, time.Now())
	return v, st, p, err
}

// On every privileged call, read the current profile again after the
// permission prompt. Reject a switch even if both local sessions are valid.
func same(before, after *ipnstate.Status) bool {
	if before == nil || after == nil || before.BackendState != after.BackendState || before.HaveNodeKey != after.HaveNodeKey || before.Version != after.Version {
		return false
	}
	if before.CurrentTailnet != nil || after.CurrentTailnet != nil {
		if before.CurrentTailnet == nil || after.CurrentTailnet == nil || before.CurrentTailnet.StableID != after.CurrentTailnet.StableID {
			return false
		}
	}
	if before.Self == nil || after.Self == nil {
		return before.Self == nil && after.Self == nil
	}
	return before.Self.ID == after.Self.ID && before.Self.UserID == after.Self.UserID
}

func apply(ctx context.Context, lc *local.Client, a action, st *ipnstate.Status, p *ipn.Prefs, secret io.Writer) error {
	_, current, prefs, e := view(ctx, lc, true)
	if e != nil || p == nil || prefs == nil || !same(st, current) || !prefs.Equals(p) || ctx.Err() != nil {
		return errCore
	}
	switch a.name {
	case "path", "path-window":
		return applyPath(ctx, lc, a, st, current, prefs)
	case "login", "login-window":
		if current.BackendState != "NeedsLogin" {
			return errInput
		}
		return login(ctx, lc, secret)
	case "logout":
		if !current.HaveNodeKey || current.Self == nil || current.Self.ID == "" || lc.Logout(ctx) != nil {
			return errCore
		}
		return nil
	}
	mask, err := a.mask(current, prefs, time.Now())
	if err != nil {
		return err
	}
	if a.name == "exit-node" && a.value != "off" {
		prior, e := selected(st, a.value, true, time.Now())
		if e != nil || prior != mask.ExitNodeID {
			return errCore
		}
	}
	expected := prefs.Clone()
	expected.ApplyEdits(mask)
	after, err := lc.EditPrefs(ctx, mask)
	if err != nil || after == nil || !expected.Equals(after) {
		return errCore
	}
	return nil
}

func loginDestination(name string, f *os.File) (io.Writer, error) {
	if name != "login" && name != "login-window" {
		return nil, nil
	}
	if f == nil {
		return nil, errAuth
	}
	info, err := f.Stat()
	if err != nil {
		return nil, errAuth
	}
	if name == "login-window" && info.Mode()&os.ModeNamedPipe != 0 {
		return f, nil
	}
	return nil, errAuth
}
