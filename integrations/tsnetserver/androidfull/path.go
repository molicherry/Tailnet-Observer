package androidfull

import (
	"context"
	"net/netip"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/fullpath"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Path control is available on the attached Full core, including when the
// user never configured a collector. It does not use the reporting channel.
type pathEngine interface {
	paths(context.Context, string) (fullpath.Snapshot, error)
	setPath(context.Context, fullpath.Change) error
}

func (c *core) paths(ctx context.Context, self string) (fullpath.Snapshot, error) {
	return fullpath.Read(ctx, c.client.DoLocalRequest, self)
}
func (c *core) setPath(ctx context.Context, change fullpath.Change) error {
	_, err := fullpath.Apply(ctx, c.client.DoLocalRequest, change)
	return err
}

// Bind choices to the verified map and current UI session. An IP or a raw
// node ID supplied by a stale activity is never accepted as a selection.
func (c *Client) pathMembers(s status, online bool) map[string]string {
	refs := map[string]string{}
	s.each(func(p protocol.PeerLinkSample, opt peerOptions) {
		if opt.ShareeNode || opt.AltSharerUserID != 0 || opt.PublicKey == "" || online && !eligible(p) {
			return
		}
		for _, addr := range p.PeerTailnetIPs {
			ip, err := netip.ParseAddr(addr)
			if err != nil || !ip.Is4() || !privateAddress(addr) {
				continue
			}
			refs[p.PeerNodeID] = c.ref("transport", strings.Join([]string{p.PeerNodeID, opt.PublicKey, addr, label(p)}, "\x00"))
			break
		}
	})
	return refs
}

func (c *Client) pathView(ctx context.Context, s status, v *View) {
	backend, ok := c.engine.(pathEngine)
	if !ok || c.prefs.Shield || c.handle == "" {
		return
	}
	state, err := backend.paths(ctx, s.Self)
	if err != nil || state.Self != s.Self {
		return
	}
	refs := c.pathMembers(s, false)
	paths, ok := state.Refs(refs)
	if !ok {
		return
	}
	for i := range v.Peers {
		v.Peers[i].PathKey = refs[v.Peers[i].id]
	}
	v.Paths = paths
	v.Presets = c.readPresets(s, refs)
}

func (c *Client) setPath(ctx context.Context, s status, a action) error {
	backend, ok := c.engine.(pathEngine)
	if !ok || a.Enabled || a.Key == "" || len(a.Relays) > fullpath.MaxRelays || c.attached == 0 || c.attached != c.plan.ID || c.prefs.Shield && a.Name != "off" {
		return errUnavailable
	}
	refs := c.pathMembers(s, a.Name != "off")
	resolve := func(handle string) string {
		for id, ref := range refs {
			if ref == handle {
				return id
			}
		}
		return ""
	}
	choice := fullpath.Change{Self: s.Self, Peer: resolve(a.Key), Mode: a.Name}
	for _, relay := range a.Relays {
		choice.Relays = append(choice.Relays, resolve(relay))
	}
	if !choice.Valid() || ctx.Err() != nil || backend.setPath(ctx, choice) != nil {
		return errUnavailable
	}
	return nil
}
