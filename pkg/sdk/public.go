package sdk

import (
	"net/netip"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func (f *FallbackController) permits(url string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.policy.Enabled && f.policy.HasBoundCredential && f.activeChannel == ChannelAuthorizedPublicFallback &&
		f.policy.AuthorizedPublicURL == url
}

// The public channel is never a dialer for local services or special-use
// addresses. Check every answer, then connect to the selected literal only.
var excludedPublic = [...]netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}
var globalIPv6 = netip.MustParsePrefix("2000::/3")

// ValidPublicDestination also guards a host's final protected socket, after
// the SDK has checked the entire DNS response and selected a literal.
func ValidPublicDestination(ip netip.Addr) bool {
	if ip.Is4In6() {
		return false
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" || protocol.IsFakeIP(ip) || protocol.IsTailnetIP(ip) || ip.Is6() && !globalIPv6.Contains(ip) {
		return false
	}
	for _, p := range excludedPublic {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}
