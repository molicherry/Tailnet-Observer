package androidfull

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"time"
)

type action struct {
	Session, Kind, Key, Name string
	Enabled                  bool
	Relays                   []string `json:",omitempty"`
}

// ref keeps raw node/profile identifiers out of the UI. A stale picker
// cannot target the same address, name or profile in a later session.
func (c *Client) ref(kind, id string) string {
	b := sha256.Sum256([]byte(c.handle + "\x00" + kind + "\x00" + id))
	return hex.EncodeToString(b[:16])
}
func (c *Client) validateAction(ctx context.Context, raw string) (action, status, error) {
	var a action
	if !c.online || c.handle == "" || len(raw) > 2048 {
		return a, status{}, errUnavailable
	}
	dec := json.NewDecoder(bytes.NewBufferString(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&a) != nil || dec.Decode(new(any)) != io.EOF || a.Session != c.handle {
		return a, status{}, errUnavailable
	}
	s, err := c.engine.status(ctx)
	if err == nil && s.state == "login" && c.session.Self == "" && a.Kind == "switch" {
		return a, s, nil
	}
	if err != nil || s.state != "ready" || s.identity != c.session {
		return a, status{}, errUnavailable
	}
	return a, s, nil
}
func (c *Client) Control(raw string) error {
	ctx, cancel := context.WithTimeout(c.ctx, 8*time.Second)
	defer cancel()
	a, s, err := c.validateAction(ctx, raw)
	if err != nil {
		return err
	}
	if a.Kind != "path" && a.Kind != "savePath" && a.Relays != nil {
		return errUnavailable
	}
	switch a.Kind {
	case "findReceivers", "useReceiver", "cancelDiscovery":
		if a.Name != "" || a.Enabled || (a.Key != "") != (a.Kind == "useReceiver") {
			return errUnavailable
		}
		switch a.Kind {
		case "useReceiver":
			return c.useReceiver(s, a.Key, time.Now())
		case "findReceivers":
			return c.findReceivers(s, time.Now())
		default:
			c.cancelDiscovery()
			return nil
		}
	case "path":
		return c.setPath(ctx, s, a)
	case "savePath", "clearPaths":
		return c.changePresets(ctx, s, a)
	case "share", "stopShare", "removeShare":
		return c.share(ctx, s, a)
	case "cancelTransfer":
		if c.transfer.busy() {
			c.transfer.cancel()
		}
		return nil
	case "switch", "addAccount":
		return c.switchProfile(ctx, s, a)
	case "probe", "passive":
		return c.selectProbes(s, a)
	case "dns", "subnets", "shield", "lan", "exit":
		return c.editNetwork(ctx, s, a)
	}
	return errUnavailable
}
