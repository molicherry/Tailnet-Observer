// Package statuspath classifies the endpoint fields from a single passive
// Tailscale status read. It does not infer the path from home DERP or bytes.
package statuspath

import (
	"net/netip"
	"strconv"
	"strings"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Selected applies to an active peer with a valid key. Callers must check
// identity, activity and expiry before counting an observation.
func Selected(direct, relay string) protocol.PathType {
	endpoint := direct
	if relay != "" {
		addr, vni, ok := strings.Cut(relay, ":vni:")
		if _, err := strconv.ParseUint(vni, 10, 24); !ok || err != nil || endpoint != "" {
			return protocol.PathTypeUnknown
		}
		endpoint = addr
	}
	ap, err := netip.ParseAddrPort(endpoint)
	if err != nil || ap.Port() == 0 || !ap.Addr().IsGlobalUnicast() || protocol.IsFakeIP(ap.Addr()) {
		return protocol.PathTypeUnknown
	}
	if relay != "" {
		return protocol.PathTypePeerRelay
	}
	if ap.Addr().Unmap().Is4() {
		return protocol.PathTypeDirectIPv4
	}
	return protocol.PathTypeDirectIPv6
}
