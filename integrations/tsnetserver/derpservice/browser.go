package derpservice

import (
	"context"
	"errors"
	"regexp"
	"time"

	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tsnet"
	"tailscale.com/types/logger"
)

var officialPage = regexp.MustCompile(`^https://login[.]tailscale[.]com/a/[A-Za-z0-9_-]{8,128}$`)

// JoinBrowser only stages a new node. The caller supplies a private terminal
// and holds the same exclusive directory lock used by Auth Key enrollment.
func JoinBrowser(ctx context.Context, dir, name string, show func(string) error) error {
	if show == nil {
		return errNotMember
	}
	return stageWithin(ctx, dir, name, 8*time.Minute, func(live context.Context, path string) (me identity, err error) {
		node := &tsnet.Server{Dir: path, Hostname: name, Logf: logger.Discard, UserLogf: logger.Discard}
		defer func() { err = errors.Join(err, node.Close()) }()
		lc, e := node.LocalClient()
		if e != nil || awaitLogin(live, lc.StatusWithoutPeers, show) != nil {
			return identity{}, errNotMember
		}
		return (&Endpoint{api: lc}).self(live)
	})
}

func awaitLogin(ctx context.Context, read func(context.Context) (*ipnstate.Status, error), show func(string) error) error {
	first, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	live := first
	page := ""
	for enrollmentActive(live) {
		s, err := read(live)
		if err != nil || s == nil || !enrollmentActive(live) {
			return errNotMember
		}
		if s.BackendState == "Running" {
			if page == "" || !s.HaveNodeKey || s.Self == nil || s.Self.ID == "" {
				return errNotMember
			}
			if s.Self.Online && s.Self.InNetworkMap && len(s.TailscaleIPs) != 0 {
				return nil
			}
		} else if s.AuthURL != "" {
			if !officialPage.MatchString(s.AuthURL) || page != "" && page != s.AuthURL {
				return errNotMember
			}
			if page == "" {
				if !enrollmentActive(live) || show(s.AuthURL) != nil || !enrollmentActive(live) {
					return errNotMember
				}
				page = s.AuthURL
				live = ctx
				cancel()
			}
		}
		select {
		case <-live.Done():
			return errNotMember
		case <-tick.C:
		}
	}
	return errNotMember
}
