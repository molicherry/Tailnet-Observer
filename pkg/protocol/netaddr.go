package protocol

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

var (
	// TailnetCGNATPrefix is Tailscale's CGNAT IPv4 range (100.64.0.0/10).
	TailnetCGNATPrefix = netip.MustParsePrefix("100.64.0.0/10")

	// TailnetULAPrefix is Tailscale's ULA IPv6 range (fd7a:115c:a1e0::/48).
	TailnetULAPrefix = netip.MustParsePrefix("fd7a:115c:a1e0::/48")

	// FakeIPPrefix covers synthetic DNS FakeIP ranges (198.18.0.0/15, including Mihomo's 198.18.0.0/16).
	FakeIPPrefix = netip.MustParsePrefix("198.18.0.0/15")

	// ErrInvalidTailnetIP indicates an address is not a valid Tailscale CGNAT/ULA IP literal.
	ErrInvalidTailnetIP = errors.New("invalid tailnet IP address")

	// ErrFakeIPForbidden indicates a synthetic FakeIP address (198.18.0.0/15) was rejected.
	ErrFakeIPForbidden = errors.New("synthetic FakeIP address is forbidden")

	// ErrInvalidPort indicates a network port outside 1..65535.
	ErrInvalidPort = errors.New("port must be between 1 and 65535")

	// ErrInvalidLoopbackTarget indicates an inbound forwarding target that is not a literal loopback host:port.
	ErrInvalidLoopbackTarget = errors.New("inbound target must be a literal loopback IP:port (127.0.0.1:port or [::1]:port)")
)

// IsTailnetIP reports whether addr belongs to Tailscale's CGNAT IPv4 or ULA IPv6 space.
func IsTailnetIP(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return false
	}
	addr = addr.Unmap()
	return TailnetCGNATPrefix.Contains(addr) || TailnetULAPrefix.Contains(addr)
}

// IsFakeIP reports whether addr belongs to synthetic FakeIP space (198.18.0.0/15).
func IsFakeIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	addr = addr.Unmap()
	return FakeIPPrefix.Contains(addr)
}

// IsLiteralLoopbackIP reports whether addr is a strict loopback literal (127.0.0.0/8 or ::1).
func IsLiteralLoopbackIP(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return false
	}
	addr = addr.Unmap()
	return addr.IsLoopback()
}

// ParseTailnetIP parses raw as a strict Tailnet IP literal (no zone, no port, no FakeIP).
func ParseTailnetIP(raw string) (netip.Addr, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return netip.Addr{}, fmt.Errorf("%w: empty value", ErrInvalidTailnetIP)
	}
	addr, err := netip.ParseAddr(trimmed)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("%w: %w", ErrInvalidTailnetIP, err)
	}
	if addr.Zone() != "" {
		return netip.Addr{}, fmt.Errorf("%w: IPv6 zone identifier is not allowed", ErrInvalidTailnetIP)
	}
	addr = addr.Unmap()
	if IsFakeIP(addr) {
		return netip.Addr{}, fmt.Errorf("%w: %s", ErrFakeIPForbidden, addr)
	}
	if !IsTailnetIP(addr) {
		return netip.Addr{}, fmt.Errorf("%w: %s is outside 100.64.0.0/10 and fd7a:115c:a1e0::/48", ErrInvalidTailnetIP, addr)
	}
	return addr, nil
}

// ValidateServerTailnetIP verifies an explicit server_tailnet_ip dial override (PRD D06, T54, 8.1.2).
func ValidateServerTailnetIP(raw string) (netip.Addr, error) {
	return ParseTailnetIP(raw)
}

// ParseStrictPort verifies port is within [1, 65535].
func ParseStrictPort(port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("%w: got %d", ErrInvalidPort, port)
	}
	return nil
}

// ParseLiteralLoopbackHostPort enforces T81 / AT35 inbound forwarding target rules:
// only literal loopback IP:port targets (127.0.0.0/8 or [::1]:port) are permitted.
// Hostnames (even "localhost"), LAN, public, CGNAT Tailnet, FakeIP, unspecified,
// and IPv6-zone targets are strictly rejected.
func ParseLiteralLoopbackHostPort(target string) (netip.AddrPort, error) {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return netip.AddrPort{}, fmt.Errorf("%w: empty target", ErrInvalidLoopbackTarget)
	}
	ap, err := netip.ParseAddrPort(trimmed)
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("%w: %w", ErrInvalidLoopbackTarget, err)
	}
	addr := ap.Addr()
	if addr.Zone() != "" {
		return netip.AddrPort{}, fmt.Errorf("%w: IPv6 zone identifier is forbidden", ErrInvalidLoopbackTarget)
	}
	if ap.Port() == 0 {
		return netip.AddrPort{}, fmt.Errorf("%w: port 0 is forbidden", ErrInvalidLoopbackTarget)
	}
	unmapped := addr.Unmap()
	if IsFakeIP(unmapped) {
		return netip.AddrPort{}, fmt.Errorf("%w: %w (%s)", ErrFakeIPForbidden, ErrInvalidLoopbackTarget, unmapped)
	}
	if !IsLiteralLoopbackIP(unmapped) {
		return netip.AddrPort{}, fmt.Errorf("%w: non-loopback address %s", ErrInvalidLoopbackTarget, unmapped)
	}
	return netip.AddrPortFrom(unmapped, ap.Port()), nil
}
