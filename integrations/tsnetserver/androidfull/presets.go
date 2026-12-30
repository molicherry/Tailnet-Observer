package androidfull

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/fullpath"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Keep the serialized JNI worker the only writer. Android private settings
// never enter an account preference request or the monitoring transport.
type presetEngine interface {
	pathEngine
	loadPresets(string) ([]byte, error)
	savePresets(string, []byte) error
}

func (*core) loadPresets(path string) ([]byte, error) {
	return privateFileLimit(path, fullpath.PresetLimit)
}
func (*core) savePresets(path string, data []byte) error { return atomicFile(path, data) }

func pathBook(s status, now time.Time) *fullpath.Book {
	if s.state != "ready" || s.Owner == 0 {
		return nil
	}
	members := make([]fullpath.Member, 0, len(s.options))
	s.each(func(p protocol.PeerLinkSample, opt peerOptions) {
		allowed := eligible(p) && !opt.ShareeNode && opt.AltSharerUserID == 0 && (opt.KeyExpiry.IsZero() || opt.KeyExpiry.After(now))
		for _, addr := range p.PeerTailnetIPs {
			ip, e := netip.ParseAddr(addr)
			if e == nil && ip.Is4() && privateAddress(addr) {
				members = append(members, fullpath.Member{Node: p.PeerNodeID, IP: ip, Key: opt.PublicKey, Name: label(p), Online: allowed})
			}
		}
	})
	return fullpath.NewBook(s.Network, s.Self, strconv.FormatUint(s.Owner, 10), members)
}

func (c *Client) presets(s status) (presetEngine, *fullpath.Book, string, []byte, error) {
	store, ok := c.engine.(presetEngine)
	if !ok || c.root == "" || s.identity != c.session || c.prefs.Shield || c.attached == 0 || c.attached != c.plan.ID {
		return nil, nil, "", nil, errUnavailable
	}
	b := pathBook(s, time.Now())
	if b == nil {
		return nil, nil, "", nil, errUnavailable
	}
	file := filepath.Join(c.root, "paths-v1-"+b.StorageID()+".json")
	raw, err := store.loadPresets(file)
	if errors.Is(err, os.ErrNotExist) {
		raw, err = nil, nil
	}
	return store, b, file, raw, err
}

func (c *Client) readPresets(s status, refs map[string]string) *fullpath.Presets {
	_, b, _, raw, err := c.presets(s)
	if err != nil {
		return nil
	}
	v, err := b.List(raw, refs, time.Now())
	if err != nil {
		return nil
	}
	return v
}

func (c *Client) changePresets(ctx context.Context, s status, a action) error {
	store, b, file, raw, err := c.presets(s)
	if err != nil || a.Enabled || ctx.Err() != nil {
		return errUnavailable
	}
	var next []byte
	switch a.Kind {
	case "savePath":
		if a.Key == "" || len(a.Relays) == 0 || len(a.Relays) > fullpath.MaxRelays {
			return errUnavailable
		}
		current, e := store.paths(ctx, s.Self)
		if e != nil {
			return errUnavailable
		}
		refs := c.pathMembers(s, true)
		var peer string
		for id, handle := range refs {
			if handle == a.Key {
				peer = id
				break
			}
		}
		active, found := current.Choice(peer)
		if !found || active.Mode != a.Name || len(active.Relays) != len(a.Relays) {
			return errUnavailable
		}
		for i, id := range active.Relays {
			if refs[id] == "" || a.Relays[i] != refs[id] {
				return errUnavailable
			}
		}
		next, err = b.Save(raw, current, peer, time.Now())
	case "clearPaths":
		if a.Key != "" || a.Name != "" || len(a.Relays) != 0 || len(raw) == 0 {
			return errUnavailable
		}
		next, err = b.Empty()
	default:
		return errUnavailable
	}
	if err != nil || ctx.Err() != nil || store.savePresets(file, next) != nil {
		return errUnavailable
	}
	check, e := store.loadPresets(file)
	if e != nil || !bytes.Equal(check, next) {
		return errUnavailable
	}
	return nil
}
