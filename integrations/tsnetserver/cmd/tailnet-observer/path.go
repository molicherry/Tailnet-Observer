package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/fullpath"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
)

// Only canonical, local Tailnet IPv4 choices. No target port, forwarding
// URL or key can enter the privileged CLI from a GTK picker.
func parsePath(args []string) (action, error) {
	if len(args) == 0 || args[0] != "path" && args[0] != "path-window" {
		return action{}, errInput
	}
	window := args[0] == "path-window"
	start := 1
	if window {
		if len(args) < 2 || len(args[1]) != 32 {
			return action{}, errInput
		}
		if _, err := hex.DecodeString(args[1]); err != nil {
			return action{}, errInput
		}
		start++
	}
	if n := len(args) - start; n < 2 || n > 2+fullpath.MaxRelays {
		return action{}, errInput
	}
	parts := args[start:]
	mode := parts[1]
	switch mode {
	case "off":
		if len(parts) != 2 {
			return action{}, errInput
		}
	case "manual":
		if len(parts) != 3 {
			return action{}, errInput
		}
	case "auto", "assist":
		if len(parts) < 3 {
			return action{}, errInput
		}
	default:
		return action{}, errInput
	}
	for i, s := range parts {
		if i == 1 {
			continue
		}
		if ip, ok := tailIP(s); !ok || !ip.Is4() || slices.Contains(parts[:i], s) {
			return action{}, errInput
		}
	}
	return action{args[0], strings.Join(args[1:], " ")}, nil
}

type transportPanel struct {
	Stamp   string
	Members []string
	Paths   []fullpath.View
	Presets *fullpath.Presets `json:",omitempty"`
}

// Bind the prompt to this profile and the exact device/address mapping.
// Neither a public key nor a stable node ID is included in the snapshot.
func pathMap(st *ipnstate.Status, now time.Time) (map[string]string, string) {
	if st == nil || st.Self == nil || st.CurrentTailnet == nil || st.BackendState != "Running" || !st.HaveNodeKey || st.Self.PublicKey.IsZero() ||
		!ingest.ValidID(string(st.Self.ID)) || !ingest.ValidID(string(st.CurrentTailnet.StableID)) || len(st.Peer) > ingest.MaxCorePeers {
		return nil, ""
	}
	refs := map[string]string{}
	byIP := map[string]bool{}
	var lines []string
	for key, p := range st.Peer {
		if p == nil || !p.InNetworkMap || p.ShareeNode || p.AltSharerUserID != 0 || key.IsZero() || p.PublicKey != key || !ingest.ValidID(string(p.ID)) || p.ID == st.Self.ID {
			continue
		}
		d := peer(p, now)
		if ip, ok := tailIP(d.IP); !ok || !ip.Is4() || d.State == "expired" || slices.Contains(st.Self.TailscaleIPs, ip) {
			continue
		}
		if refs[string(p.ID)] != "" || byIP[d.IP] {
			return nil, ""
		}
		refs[string(p.ID)] = d.IP
		byIP[d.IP] = true
		lines = append(lines, strings.Join([]string{string(p.ID), key.String(), d.IP, d.Name}, "\x00"))
	}
	slices.Sort(lines)
	digest := sha256.Sum256([]byte("full-path-v1\x00" + string(st.CurrentTailnet.StableID) + "\x00" + string(st.Self.ID) + "\x00" + st.Self.PublicKey.String() + "\x00" + strings.Join(lines, "\x01")))
	return refs, hex.EncodeToString(digest[:16])
}

func pathTarget(a action, st *ipnstate.Status, now time.Time) (fullpath.Change, error) {
	var no fullpath.Change
	parts := strings.Split(a.value, " ")
	if _, err := parsePath(append([]string{a.name}, parts...)); err != nil {
		return no, errInput
	}
	refs, stamp := pathMap(st, now)
	if stamp == "" {
		return no, errCore
	}
	if a.name == "path-window" {
		if parts[0] != stamp {
			return no, errCore
		}
		parts = parts[1:]
	}
	c := fullpath.Change{Self: string(st.Self.ID), Mode: parts[1]}
	for i, s := range parts {
		if i == 1 {
			continue
		}
		var id string
		for member, addr := range refs {
			if s == addr {
				id = member
				break
			}
		}
		if id == "" {
			return no, errInput
		}
		if c.Mode != "off" {
			actual, err := selected(st, s, false, now)
			if err != nil || string(actual) != id {
				return no, errInput
			}
		}
		if i == 0 {
			c.Peer = id
		} else {
			c.Relays = append(c.Relays, id)
		}
	}
	if !c.Valid() {
		return no, errInput
	}
	return c, nil
}

func applyPath(ctx context.Context, lc *local.Client, a action, st, current *ipnstate.Status, p *ipn.Prefs) error {
	now := time.Now()
	first, err := pathTarget(a, st, now)
	if err != nil {
		return err
	}
	change, err := pathTarget(a, current, now)
	_, before := pathMap(st, now)
	_, after := pathMap(current, now)
	if err != nil || before == "" || before != after || first.Self != change.Self || first.Peer != change.Peer || !slices.Equal(first.Relays, change.Relays) ||
		!same(st, current) || p == nil || p.ShieldsUp && change.Mode != "off" {
		return errCore
	}
	if _, err := fullpath.Apply(ctx, lc.DoLocalRequest, change); err != nil {
		return errCore
	}
	return nil
}

func readPaths(ctx context.Context, lc *local.Client, st *ipnstate.Status) *transportPanel {
	now := time.Now()
	refs, stamp := pathMap(st, now)
	if stamp == "" {
		return nil
	}
	s, err := fullpath.Read(ctx, lc.DoLocalRequest, string(st.Self.ID))
	if err != nil {
		return nil
	}
	paths, ok := s.Refs(refs)
	if !ok {
		return nil
	}
	v := &transportPanel{Stamp: stamp, Paths: paths, Members: []string{}}
	for _, ip := range refs {
		v.Members = append(v.Members, ip)
	}
	slices.Sort(v.Members)
	return v
}

func pathMetrics(q fullpath.Quality) string {
	if q.Sent == 0 {
		return "往返 —  超时率 —  抖动 —  回包 —"
	}
	value := func(n *float64, suffix string) string {
		if n == nil {
			return "—"
		}
		if *n > 0 && *n < 0.1 {
			return "<0.1" + suffix
		}
		return fmt.Sprintf("%.1f%s", *n, suffix)
	}
	return fmt.Sprintf("往返 %s  超时率 %s  抖动 %s  回包 %d/%d", value(q.RTT, " ms"), value(q.Loss, "%"), value(q.Jitter, " ms"), q.Replies, q.Sent)
}

func showPaths(out io.Writer, panel *transportPanel, devices []device) error {
	if panel == nil {
		return errCore
	}
	names := map[string]string{}
	for _, d := range devices {
		names[d.IP] = d.Name
	}
	if panel.Presets != nil {
		for _, p := range panel.Presets.Items {
			if _, err := fmt.Fprintf(out, "本机预设 · %s · 仅供核对，未自动应用\n  tailnet-observer path %s %s %s\n", names[p.Peer], p.Peer, p.Mode, strings.Join(p.Relays, " ")); err != nil {
				return err
			}
		}
		if panel.Presets.Hidden > 0 {
			if _, err := fmt.Fprintf(out, "另有 %d 条预设过期或设备不可用。\n", panel.Presets.Hidden); err != nil {
				return err
			}
		}
	}
	if len(panel.Paths) == 0 {
		_, err := fmt.Fprintln(out, "当前全部使用默认路径。未配置内网 DERP 选路。")
		return err
	}
	var b strings.Builder
	for _, p := range panel.Paths {
		via := "默认路径"
		if p.Relay != "" {
			via = names[p.Relay] + " " + p.Relay
		}
		fmt.Fprintf(&b, "%s %s · %s · %s  (%s)  中继发 / 收 %d / %d 包\n", names[p.Peer], p.Peer, p.Mode, via, p.Reason, p.Sent, p.Received)
		h := p.Hints
		if h != nil && h.Wait > 0 {
			fmt.Fprintf(&b, "  本轮采样时剩余约 %d 秒\n", h.Wait)
		}
		fmt.Fprintln(&b, "  直连", pathMetrics(p.Direct))
		if h != nil {
			fmt.Fprintln(&b, "    "+h.Direct)
		}
		for i, r := range p.Relays {
			fmt.Fprintln(&b, "  候选", names[r.ID], r.ID, r.State, pathMetrics(r.Quality))
			if h != nil && i < len(h.Relays) {
				fmt.Fprintln(&b, "    "+h.Relays[i])
			}
		}
		if h != nil {
			fmt.Fprintln(&b, "  近 10 轮选路探测，分数越低越好。超时率不代表业务丢包率。")
		}
		if p.Delta != nil {
			fmt.Fprintln(&b, "  "+p.Delta.Summary())
		}
	}
	_, err := io.WriteString(out, b.String())
	return err
}
