package windowsfull

import (
	"cmp"
	"crypto/sha256"
	"net/netip"
	"slices"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Only the two native processes build this list, independently, from the
// currently authenticated system service. A label is never a trust root.
type ReceiverPeer struct {
	ID, DNSName, HostName string
	IPs                   []netip.Addr
	Tags                  []string
	Eligible              bool
}

type ReceiverOption struct {
	Name string
	IP   netip.Addr
	Pin  [32]byte
	Hint bool
}

func ReceiverPin(tailnet, local, remote string, ip netip.Addr) [32]byte {
	if !ingest.ValidID(tailnet) || !ingest.ValidID(local) || !ingest.ValidID(remote) || remote == local ||
		!ip.Is4() || !protocol.IsTailnetIP(ip) {
		return [32]byte{}
	}
	return sha256.Sum256([]byte("observer-full/receiver-v1\x00" + tailnet + "\x00" + local + "\x00" + remote + "\x00" + ip.String()))
}

func receiverHint(label string) bool {
	if label == "observer-server" {
		return true
	}
	suffix, ok := strings.CutPrefix(label, "observer-server-")
	return ok && len(suffix) > 0 && len(suffix) <= 6 && suffix[0] != '0' && strings.Trim(suffix, "0123456789") == ""
}

// Suppress ambiguous addresses even if one claimant is offline or shared.
// The name is displayed together with the address in the native picker.
func ReceiverOptions(tailnet, local string, peers []ReceiverPeer) []ReceiverOption {
	ids := make(map[string]int)
	ips := make(map[netip.Addr]int)
	for _, p := range peers {
		ids[p.ID]++
		for _, a := range p.IPs {
			ips[a.Unmap()]++
		}
	}
	var options []ReceiverOption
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
		pin := ReceiverPin(tailnet, local, p.ID, ip)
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
		hint := receiverHint(label) || receiverHint(strings.ToLower(p.HostName)) || slices.Contains(p.Tags, "tag:observer-server")
		options = append(options, ReceiverOption{label, ip, pin, hint})
	}
	slices.SortFunc(options, func(a, b ReceiverOption) int {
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

const (
	ReceiverLimit     = 4
	ReceiverFrameSize = 2 + 32*ReceiverLimit
)

// Response to a single, short-lived discovery worker. No addresses, labels,
// account identifiers or credentials cross the output pipe.
type ReceiverResult struct {
	Existing bool
	Verified [][32]byte
}

func (r ReceiverResult) Frame() ([]byte, error) {
	if len(r.Verified) > ReceiverLimit || r.Existing && len(r.Verified) != 0 {
		return nil, errMonitorFrame
	}
	b := make([]byte, ReceiverFrameSize)
	b[0], b[1] = 'r', byte(len(r.Verified))
	if r.Existing {
		b[1] = 0xff
	}
	for i, pin := range r.Verified {
		if pin == [32]byte{} || slices.Contains(r.Verified[:i], pin) {
			return nil, errMonitorFrame
		}
		copy(b[2+i*32:], pin[:])
	}
	return b, nil
}

func ReadReceivers(b []byte) (ReceiverResult, error) {
	var r ReceiverResult
	if len(b) != ReceiverFrameSize || b[0] != 'r' {
		return r, errMonitorFrame
	}
	if b[1] == 0xff {
		r.Existing = true
	} else if b[1] <= ReceiverLimit {
		for i := 0; i < int(b[1]); i++ {
			r.Verified = append(r.Verified, [32]byte(b[2+i*32:]))
		}
	} else {
		return r, errMonitorFrame
	}
	expected, err := r.Frame()
	if err != nil || !slices.Equal(b, expected) {
		return ReceiverResult{}, errMonitorFrame
	}
	return r, nil
}
