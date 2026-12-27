// Package enroll submits only an explicit local device Auth Key to a
// previously verified unregistered Full core. It never selects an account.
package enroll

import (
	"context"

	"github.com/molicherry/Tailnet-Observer/internal/joinkey"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
)

type startRequest struct{}

func StartRequest(ctx context.Context) bool {
	return ctx.Value(startRequest{}) == true
}

type Core interface {
	Status(context.Context) (*ipnstate.Status, error)
	GetPrefs(context.Context) (*ipn.Prefs, error)
	Start(context.Context, ipn.Options) error
	StartLoginInteractive(context.Context) error
}

func Eligible(s *ipnstate.Status, p *ipn.Prefs) bool {
	return s != nil && s.BackendState == "NeedsLogin" && !s.HaveNodeKey && (s.Self == nil || s.Self.ID == "") &&
		p != nil && (p.ControlURL == "" || ipn.IsLoginServerSynonym(p.ControlURL)) &&
		(p.Persist == nil || (p.Persist.NodeID == "" && p.Persist.UserProfile.ID == 0 && p.Persist.UserProfile.LoginName == ""))
}

// Begin accepts responsibility for clearing input, including stale and
// cancelled calls. A successful return confirms submission only.
func Begin(ctx context.Context, core Core, before *ipnstate.Status, prefs *ipn.Prefs, input []byte) error {
	defer clear(input)
	if !joinkey.Valid(input) {
		return joinkey.ErrInvalid
	}
	if ctx.Err() != nil || !Eligible(before, prefs) {
		return joinkey.ErrUnavailable
	}
	p, err := core.GetPrefs(ctx)
	if err != nil || p == nil || !p.Equals(prefs) {
		return joinkey.ErrUnavailable
	}
	st, err := core.Status(ctx)
	if err != nil || !Eligible(st, p) || st.Version != before.Version || st.AuthURL != before.AuthURL || ctx.Err() != nil {
		return joinkey.ErrUnavailable
	}
	update := p.Clone()
	update.Persist = nil
	update.WantRunning = true
	update.LoggedOut = false
	return joinkey.Consume(input, func(secret string) error {
		if ctx.Err() != nil || core.Start(context.WithValue(ctx, startRequest{}, true), ipn.Options{AuthKey: secret, UpdatePrefs: update}) != nil || ctx.Err() != nil {
			return joinkey.ErrUnavailable
		}
		// This mirrors the upstream up command on a profile without a node key.
		return core.StartLoginInteractive(ctx)
	})
}
