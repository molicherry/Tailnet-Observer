package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/fullpath"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/types/key"
)

// Never pass node IDs, public keys or addresses to the renderer. Only
// labelled members of the verified snapshot have a window-local handle.
type PathDevice struct {
	Key    string `json:"key"`
	Name   string `json:"name"`
	Online bool   `json:"online"`
	Slot   string `json:"slot,omitempty"`
}
type PathPanel struct {
	Devices []PathDevice      `json:"devices"`
	Paths   []fullpath.View   `json:"paths"`
	Presets *fullpath.Presets `json:"presets,omitempty"`
}
type pathMember struct {
	id, name string
	ip       netip.Addr
	pub      key.NodePublic
	online   bool
}
type pathSelection struct {
	byHandle map[string]pathMember
	snapshot fullpath.Snapshot
}

func pathMembers(st *ipnstate.Status, now time.Time) []pathMember {
	if st == nil || st.Self == nil || !ingest.ValidID(string(st.Self.ID)) || st.BackendState != "Running" || len(st.Peer) > ingest.MaxCorePeers {
		return nil
	}
	var out []pathMember
	names, ids, ips := map[string]int{}, map[string]int{}, map[netip.Addr]int{}
	for pub, p := range st.Peer {
		if p == nil || pub.IsZero() || p.PublicKey != pub || p.ID == st.Self.ID || !ingest.ValidID(string(p.ID)) || !p.InNetworkMap || expired(p, now) || p.ShareeNode || p.AltSharerUserID != 0 {
			continue
		}
		name := localMachineLabel(p)
		if name == "" {
			continue
		}
		var address netip.Addr
		for _, ip := range p.TailscaleIPs {
			if !ip.Is4() || !protocol.IsTailnetIP(ip) {
				continue
			}
			if address.IsValid() {
				address = netip.Addr{}
				break
			}
			address = ip
		}
		if !address.IsValid() {
			continue
		}
		m := pathMember{id: string(p.ID), name: name, ip: address, pub: pub, online: p.Online}
		out = append(out, m)
		names[name]++
		ids[m.id]++
		ips[address]++
	}
	out = slices.DeleteFunc(out, func(m pathMember) bool { return names[m.name] != 1 || ids[m.id] != 1 || ips[m.ip] != 1 })
	slices.SortFunc(out, func(a, b pathMember) int { return cmp.Compare(a.name, b.name) })
	return out
}

func (d *Desktop) pathPanel(o *observation, slots map[string]string) *PathPanel {
	s := o.state
	if s.transport == nil || s.state != "Running" || s.prefs.shields || !s.prefs.want || s.node == "" || s.transport.Self != string(s.node) {
		return nil
	}
	if d.pathSalt == "" {
		d.pathSalt = rand.Text()
	}
	panel := &PathPanel{Devices: []PathDevice{}}
	refs := make(map[string]string)
	sel := &pathSelection{byHandle: make(map[string]pathMember), snapshot: *s.transport}
	for _, m := range s.pathPeers {
		digest := sha256.Sum256([]byte(d.pathSalt + "\x00" + string(s.profile) + "\x00" + string(s.node) + "\x00" + m.id + "\x00" + m.pub.String()))
		ref := hex.EncodeToString(digest[:16])
		refs[m.id] = ref
		sel.byHandle[ref] = m
		panel.Devices = append(panel.Devices, PathDevice{Key: ref, Name: m.name, Online: m.online, Slot: slots[m.id]})
	}
	var ok bool
	panel.Paths, ok = s.transport.Refs(refs)
	if !ok {
		return nil
	}
	panel.Presets = d.listPresets(s, refs)
	o.path = sel
	return panel
}

type pathAPI interface {
	readPaths(context.Context, string) (fullpath.Snapshot, error)
	setPath(context.Context, fullpath.Change) (fullpath.Snapshot, error)
}

func (lc localCore) readPaths(ctx context.Context, self string) (fullpath.Snapshot, error) {
	return fullpath.Read(ctx, lc.DoLocalRequest, self)
}
func (lc localCore) setPath(ctx context.Context, c fullpath.Change) (fullpath.Snapshot, error) {
	return fullpath.Apply(ctx, lc.DoLocalRequest, c)
}

func (d *Desktop) controlPath(ctx context.Context, o *observation, raw string) string {
	if len(raw) > 180 || o.path == nil || d.actions.confirm == nil || d.actions.read == nil || o.state.state != "Running" || o.state.prefs.shields || !o.state.prefs.want {
		return "unavailable"
	}
	if raw == "path:clear" || strings.HasPrefix(raw, "path:save:") {
		return d.editPresets(ctx, o, raw)
	}
	parts := strings.Split(raw, ":")
	if len(parts) < 3 || len(parts) > 3+fullpath.MaxRelays || parts[0] != "path" {
		return "unavailable"
	}
	c := fullpath.Change{Self: string(o.state.node), Mode: parts[1]}
	var chosen []pathMember
	var names []string
	for i, handle := range parts[2:] {
		m, ok := o.path.byHandle[handle]
		if !ok || !m.online && c.Mode != "off" {
			return "unavailable"
		}
		chosen = append(chosen, m)
		if i == 0 {
			c.Peer = m.id
		} else {
			c.Relays = append(c.Relays, m.id)
			names = append(names, m.name)
		}
	}
	if !c.Valid() || o.path.snapshot.Matches(c) {
		return "unavailable"
	}
	// A fresh native prompt names the real choices. Never interpolate web text.
	mode := map[string]string{"manual": "手动指定中继", "auto": "自动择优", "assist": "配合对端", "off": "恢复默认路径"}[c.Mode]
	message := "对端为 " + chosen[0].name + "。确认" + mode + "吗？"
	if c.Mode != "off" {
		message += "\n\n信任的内网中继　" + strings.Join(names, "、") + "\n需要两端都允许。约每 2 秒测量一次，可能改变与此设备的通信路径。关闭后恢复默认，核心重启后失效。"
	}
	yes, err := d.actions.confirm(ctx, message)
	if err != nil {
		return "unavailable"
	}
	if !yes {
		return "cancelled"
	}
	if time.Since(o.at) > observationLifetime || ctx.Err() != nil {
		return "refresh"
	}
	check, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	current, api, err := d.actions.read(check)
	connector, ok := api.(pathAPI)
	if err != nil || !ok || !current.same(o.state) || time.Since(o.at) > observationLifetime {
		return "refresh"
	}
	for _, m := range chosen {
		if !slices.Contains(current.pathPeers, m) {
			return "refresh"
		}
	}
	before, err := connector.readPaths(check, c.Self)
	if err != nil || !o.path.snapshot.SameChoice(before, c.Peer) || check.Err() != nil || time.Since(o.at) > observationLifetime {
		return "refresh"
	}
	after, err := connector.setPath(check, c)
	if err != nil || !after.Matches(c) {
		return "unconfirmed"
	}
	if c.Mode == "off" {
		return "path-native"
	}
	return "path-set"
}
