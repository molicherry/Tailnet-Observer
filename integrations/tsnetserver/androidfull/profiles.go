package androidfull

import (
	"context"
	"strings"
	"tailscale.com/ipn"
	"time"
	"unicode"
)

type loginChoice struct {
	id, node, name string
	current        bool
}
type profiles interface {
	listProfiles(context.Context) ([]loginChoice, error)
	switchTo(context.Context, string) error
}

func (c *core) listProfiles(ctx context.Context) ([]loginChoice, error) {
	current, all, err := c.client.ProfileStatus(ctx)
	if err != nil || len(all) > 128 {
		return nil, errUnavailable
	}
	var out []loginChoice
	for _, p := range all {
		if p.ID == "" || p.NodeID == "" {
			continue
		}
		name := p.Name
		if name == "" {
			name = p.UserProfile.DisplayName
		}
		if name == "" || len(name) > 256 || strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
			continue
		}
		out = append(out, loginChoice{string(p.ID), string(p.NodeID), name, p.ID == current.ID})
	}
	return out, nil
}
func (c *core) switchTo(ctx context.Context, id string) error {
	if id == "" {
		if err := c.client.SwitchToEmptyProfile(ctx); err != nil {
			return errUnavailable
		}
		return c.login(ctx)
	}
	if err := c.client.SwitchProfile(ctx, ipn.ProfileID(id)); err != nil {
		return errUnavailable
	}
	// A saved profile may have been explicitly stopped earlier.
	if _, err := c.client.EditPrefs(ctx, &ipn.MaskedPrefs{Prefs: ipn.Prefs{WantRunning: true}, WantRunningSet: true}); err != nil {
		return errUnavailable
	}
	return nil
}

// Tools are requested by the foreground screen only, separately from the
// telemetry snapshot and the background notification.
type Tools struct {
	Session        string
	Account        string
	Profiles       []Choice
	ProfilesKnown  bool
	DropAvailable  bool
	InboxAvailable bool
	Targets        []Choice
	Waiting        []Waiting
	DriveAvailable bool
	Shares         []ShareView
}

func (c *Client) Tools() Tools {
	if !c.online || c.handle == "" {
		return Tools{}
	}
	ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
	defer cancel()
	s, err := c.engine.status(ctx)
	if err != nil || s.identity != c.session || s.state != "ready" && s.state != "login" {
		return Tools{}
	}
	v := Tools{Session: c.handle}
	if p, ok := c.engine.(profiles); ok {
		if items, err := p.listProfiles(ctx); err == nil {
			v.ProfilesKnown = true
			for _, item := range items {
				if item.current {
					if item.node == s.Self {
						v.Account = item.name
					}
				} else {
					v.Profiles = append(v.Profiles, Choice{c.ref("profile", item.id+"\x00"+item.node), item.name})
				}
			}
		}
	}
	if c.attached != 0 && c.attached == c.plan.ID && s.state == "ready" {
		c.dropView(ctx, s, &v)
		c.driveView(ctx, s, &v)
	}
	after, err := c.engine.status(ctx)
	if err != nil || s.identity != after.identity || s.state != after.state {
		return Tools{}
	}
	return v
}
func (c *Client) switchProfile(ctx context.Context, s status, a action) error {
	p, ok := c.engine.(profiles)
	if !ok || c.transfer.busy() {
		return errUnavailable
	}
	all, err := p.listProfiles(ctx)
	if err != nil {
		return errUnavailable
	}
	var id, expect string
	if a.Kind == "switch" {
		for _, item := range all {
			if !item.current && c.ref("profile", item.id+"\x00"+item.node) == a.Key {
				if id != "" {
					return errUnavailable
				}
				id, expect = item.id, item.node
			}
		}
		if id == "" || expect == "" {
			return errUnavailable
		}
	} else if a.Kind != "addAccount" || s.state != "ready" || a.Key != "" {
		return errUnavailable
	}
	// Disable the source grant before releasing the old TUN. Never infer
	// permission to report for a different account or reuse a stale queue.
	if err = c.StopReport(); err != nil {
		return err
	}
	if err = c.reset(); err != nil {
		return err
	}
	if err = p.switchTo(ctx, id); err != nil {
		return errUnavailable
	}
	c.expect = expect
	return nil
}
