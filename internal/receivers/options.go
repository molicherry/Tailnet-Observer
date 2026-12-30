// Package receivers filters the current local network map for an explicitly
// requested receiver picker. Neither names nor tags are proofs of identity.
// It has no sockets, credentials, peer lookup or registration operations.
package receivers

import (
	"cmp"
	"crypto/sha256"
	"net/netip"
	"slices"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const Limit = 4

type Peer struct {
	ID, DNSName, HostName string
	IPs                   []netip.Addr
	Tags                  []string
	Eligible              bool
}

type Option struct {
	Name string
	IP   netip.Addr
	Pin  [32]byte
	Hint bool
}

func Pin(tailnet, local, remote string, ip netip.Addr) [32]byte {
	if !ingest.ValidID(tailnet) || !ingest.ValidID(local) || !ingest.ValidID(remote) || remote == local ||
		!ip.Is4() || !protocol.IsTailnetIP(ip) {
		return [32]byte{}
	}
	return sha256.Sum256([]byte("observer-full/receiver-v1\x00" + tailnet + "\x00" + local + "\x00" + remote + "\x00" + ip.String()))
}

func Hint(label string) bool {
	if label == "observer-server" {
		return true
	}
	suffix, ok := strings.CutPrefix(label, "observer-server-")
	return ok && len(suffix) > 0 && len(suffix) <= 6 && suffix[0] != '0' && strings.Trim(suffix, "0123456789") == ""
}

// Suppress ambiguous addresses even if one claimant is offline or shared.
// The name is displayed together with the address in the native picker.
func Options(tailnet, local string, peers []Peer) []Option {
	ids := make(map[string]int)
	ips := make(map[netip.Addr]int)
	for _, p := range peers {
		ids[p.ID]++
		for _, a := range p.IPs {
			ips[a.Unmap()]++
		}
	}
	var options []Option
	for _, p := range peers {
		if !p.Eligible || ids[p.ID] != 1 {
			continue
		}
		var ip netip.Addr
		for _, a := range p.IPs {
			if a.Is4() && protocol.IsTailnetIP(a) {
				if ip.IsValid() {
					ip = netip.Addr{}
					break
				}
				ip = a
			}
		}
		if !ip.IsValid() || ips[ip] != 1 {
			continue
		}
		pin := Pin(tailnet, local, p.ID, ip)
		if pin == [32]byte{} {
			continue
		}
		label, _, _ := strings.Cut(p.DNSName, ".")
		if label == "" {
			label = p.HostName
		}
		label = strings.ToLower(label)
		if !protocol.ValidMachineName(label) || strings.Contains(label, "tskey-") || strings.EqualFold(label, p.ID) {
			continue
		}
		hint := Hint(label) || Hint(strings.ToLower(p.HostName)) || slices.Contains(p.Tags, "tag:observer-server")
		options = append(options, Option{label, ip, pin, hint})
	}
	slices.SortFunc(options, func(a, b Option) int {
		if a.Hint != b.Hint {
			if a.Hint {
				return -1
			}
			return 1
		}
		if byName := cmp.Compare(a.Name, b.Name); byName != 0 {
			return byName
		}
		return a.IP.Compare(b.IP)
	})
	return options
}
