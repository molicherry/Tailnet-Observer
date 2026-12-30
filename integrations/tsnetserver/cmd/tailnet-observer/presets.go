package main

import (
	"encoding/hex"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/fullpath"
	"tailscale.com/ipn/ipnstate"
)

// The desktop carries the same snapshot stamp and ordered selection shown
// in its confirmation. CLI save selects the exact peer in the current map.
func parsePreset(args []string) (action, error) {
	if len(args) < 2 {
		return action{}, errInput
	}
	switch args[0] {
	case "preset":
		if len(args) == 2 && args[1] == "clear" {
			return action{"preset", "clear"}, nil
		}
		if len(args) != 3 || args[1] != "save" {
			return action{}, errInput
		}
		if ip, ok := tailIP(args[2]); !ok || !ip.Is4() {
			return action{}, errInput
		}
		return action{"preset", args[2]}, nil
	case "preset-window":
		if len(args) < 3 || len(args[1]) != 32 {
			return action{}, errInput
		}
		if _, err := hex.DecodeString(args[1]); err != nil {
			return action{}, errInput
		}
		if len(args) == 3 && args[2] == "clear" {
			return action{"preset-window", args[1] + " clear"}, nil
		}
		change, err := parsePath(append([]string{"path-window"}, args[1:]...))
		if err != nil || len(args) < 5 || args[3] == "off" {
			return action{}, errInput
		}
		return action{"preset-window", change.value}, nil
	}
	return action{}, errInput
}

func linuxBook(st *ipnstate.Status, stamp string, now time.Time) (*fullpath.Book, map[string]string) {
	refs, revision := pathMap(st, now)
	if revision == "" || stamp != revision || st.Self.UserID == 0 || st.Self.ShareeNode || st.Self.AltSharerUserID != 0 {
		return nil, nil
	}
	members := make([]fullpath.Member, 0, len(refs))
	for k, p := range st.Peer {
		if p == nil {
			continue
		}
		id := string(p.ID)
		d := peer(p, now)
		for _, ip := range p.TailscaleIPs {
			if ip.Is4() {
				members = append(members, fullpath.Member{Node: id, Name: d.Name, IP: ip, Key: k.String(), Online: refs[id] == ip.String() && d.State == "online"})
			}
		}
	}
	return fullpath.NewBook(string(st.CurrentTailnet.StableID), string(st.Self.ID), strconv.FormatUint(uint64(st.Self.UserID), 10), members), refs
}

func presetCommand(a action, st *ipnstate.Status, s fullpath.Snapshot, now time.Time) (*fullpath.Book, string, error) {
	_, stamp := pathMap(st, now)
	b, refs := linuxBook(st, stamp, now)
	if b == nil || s.Self != string(st.Self.ID) {
		return nil, "", errCore
	}
	arg := a.value
	if a.name == "preset-window" {
		prefix, rest, found := strings.Cut(arg, " ")
		if !found || prefix != stamp {
			return nil, "", errCore
		}
		arg = rest
		if arg != "clear" {
			c, err := pathTarget(action{name: "path-window", value: a.value}, st, now)
			if err != nil || c.Mode == "off" || !s.Matches(c) {
				return nil, "", errCore
			}
			return b, c.Peer, nil
		}
	} else if a.name != "preset" {
		return nil, "", errInput
	}
	if arg == "clear" {
		return b, "", nil
	}
	ip, err := netip.ParseAddr(arg)
	if err != nil || !ip.Is4() {
		return nil, "", errInput
	}
	for node, ref := range refs {
		if ref == arg {
			return b, node, nil
		}
	}
	return nil, "", errInput
}
