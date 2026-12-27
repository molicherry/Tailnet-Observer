package main

import (
	"context"
	"crypto/sha256"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/joinkey"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
)

type keyStartContext struct{}
type keySubmitter interface {
	startWithKey(context.Context, controlState, []byte) error
}

// A new local profile is the only supported destination. Existing or
// expired identities stay on the normal browser/account-management path.
func keyOpportunity(st *ipnstate.Status, p *ipn.Prefs, ref profileRef) (bool, [32]byte) {
	if st == nil || st.BackendState != "NeedsLogin" || st.HaveNodeKey || (st.Self != nil && st.Self.ID != "") ||
		p == nil || !official(p.ControlURL) || !official(ref.ControlURL) || ref.ID != "" || ref.NodeID != "" ||
		(p.Persist != nil && (p.Persist.NodeID != "" || p.Persist.UserProfile.ID != 0 || p.Persist.UserProfile.LoginName != "")) ||
		(st.AuthURL != "" && !officialLogin.MatchString(st.AuthURL)) {
		return false, [32]byte{}
	}
	return true, sha256.Sum256([]byte(st.AuthURL))
}

// The WebView receives only the action name and an opaque revision. A
// native password dialog performs both the input and the confirmation.
func (d *Desktop) enrollKey(ctx context.Context, o *observation) string {
	if d.actions.key == nil || ctx.Err() != nil || d.sharing.Load() != nil {
		return "unavailable"
	}
	input, ok, e := d.actions.key(ctx)
	defer clear(input)
	if e != nil {
		return "unavailable"
	}
	if !ok {
		return "cancelled"
	}
	if !joinkey.Valid(input) {
		return "key-invalid"
	}
	if ctx.Err() != nil || time.Since(o.at) > observationLifetime {
		return "refresh"
	}
	check, cancel := context.WithTimeout(ctx, 8*time.Second)
	current, api, e := d.actions.read(check)
	cancel()
	target, supported := api.(keySubmitter)
	if e != nil || !supported || !current.same(o.state) || !current.keyEntry ||
		ctx.Err() != nil || time.Since(o.at) > observationLifetime {
		return "refresh"
	}
	write, stop := context.WithTimeout(ctx, 20*time.Second)
	defer stop()
	if target.startWithKey(write, current, input) != nil {
		return "unconfirmed"
	}
	d.previous = nil
	d.trail = linkHistory{}
	return "key-submitted"
}

func (lc localCore) startWithKey(ctx context.Context, expected controlState, input []byte) error {
	defer clear(input)
	before, e := lc.current(ctx)
	if e != nil || before.ID != expected.profile || before.LocalUserID != expected.user || before.NodeID != expected.node ||
		expected.state != "NeedsLogin" || !expected.keyEntry {
		return errControl
	}
	p, e := lc.GetPrefs(ctx)
	if e != nil || p == nil || !settings(p).same(expected.prefs) {
		return errControl
	}
	st, e := lc.Status(ctx)
	can, page := keyOpportunity(st, p, before)
	if e != nil || !can || page != expected.loginPage {
		return errControl
	}
	after, e := lc.current(ctx)
	if e != nil || before != after || ctx.Err() != nil {
		return errControl
	}
	update := p.Clone()
	update.Persist = nil
	update.WantRunning = true
	update.LoggedOut = false
	return joinkey.Consume(input, func(key string) error {
		if ctx.Err() != nil || lc.Start(context.WithValue(ctx, keyStartContext{}, true), ipn.Options{AuthKey: key, UpdatePrefs: update}) != nil || ctx.Err() != nil {
			return errControl
		}
		return lc.StartLoginInteractive(ctx)
	})
}
