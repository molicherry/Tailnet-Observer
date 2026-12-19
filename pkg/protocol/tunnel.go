package protocol

import "strings"

// ValidTunnelHost accepts one canonical public DNS hostname, never a URL,
// address literal, wildcard, private Tailnet name or user-selected port.
func ValidTunnelHost(host string) bool {
	if len(host) > 253 || host != strings.ToLower(host) || host == "ts.net" || strings.HasSuffix(host, ".ts.net") {
		return false
	}
	names := strings.Split(host, ".")
	if len(names) < 2 || strings.Trim(names[len(names)-1], "0123456789") == "" {
		return false
	}
	for _, s := range names {
		if !ValidMachineName(s) {
			return false
		}
	}
	return true
}
