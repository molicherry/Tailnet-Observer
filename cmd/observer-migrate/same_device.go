package main

import (
	"encoding/json"
	"net/netip"
	"slices"
	"strings"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// A same-device handoff is more restrictive than a separate login.
// The system package may report the exact upstream revision and build stamp.
func sameLinuxRelease(v string) bool {
	if !nativeVersionFor("linux", v) {
		return false
	}
	const release = "1.106.4"
	if v == release {
		return true
	}
	stamp, ok := strings.CutPrefix(v, release+"-t")
	commit, _, _ := strings.Cut(stamp, "-g")
	return ok && len(commit) >= 7 && strings.HasPrefix("495fc46e0376ace00c2c941cafd9d43a7be01e73", commit)
}

func (b baseline) canPreserveLinux() bool {
	return sameLinuxRelease(b.Version) && !b.Identity.Policy.Unattended &&
		digest.MatchString(b.Identity.Addresses) && digest.MatchString(b.Identity.Device) &&
		digest.MatchString(b.Daemon)
}

func addressSet(ips []netip.Addr) (string, error) {
	sorted := slices.Clone(ips)
	slices.SortFunc(sorted, netip.Addr.Compare)
	var data []byte
	for i, ip := range sorted {
		if !protocol.IsTailnetIP(ip) || ip.Zone() != "" || ip.Is4In6() || i > 0 && sorted[i-1] == ip {
			return "", errIdentity
		}
		data = append(ip.AppendTo(data), 0)
	}
	if len(data) == 0 {
		return "", errIdentity
	}
	return hash(data), nil
}

// A display name is not a node identifier. Independently compare the
// names, account and assigned tags, without journaling any cleartext.
// A tailnet without MagicDNS can have an empty DNS name.
func deviceDigest(st localStatus) string {
	s := st.Self
	if s == nil || s.HostName == "" && s.DNSName == "" {
		return ""
	}
	tags := append([]string{}, s.Tags...)
	slices.Sort(tags)
	b, err := json.Marshal([]any{s.HostName, s.DNSName, s.UserID, tags})
	if err != nil {
		return ""
	}
	return hash(b)
}
