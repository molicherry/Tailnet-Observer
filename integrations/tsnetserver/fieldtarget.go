package main

import (
	"errors"
	"net/netip"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Both private transports use the approved field-test port. The HTTPS
// origin is never replaced with an IP, even when using a pinned dialer.
const fieldPort = 8080
const fieldCTNotice = "Scheme C uses a pre-issued public CA certificate. Names and SANs may remain public in Certificate Transparency (CT) logs after revocation. No certificate will be requested."

type fieldOptions struct {
	domain    string
	ipv6      bool
	keyPrompt bool
}

// Keep progress and archived check summaries free of domain and node names.
func (o fieldOptions) summary() string {
	if o.domain == "" {
		return "Scheme A selected. HTTP over pinned Tailnet IPv4."
	}
	family := "IPv4"
	if o.ipv6 {
		family = "IPv6"
	}
	return "Scheme C selected. HTTPS over pinned Tailnet " + family + ".\n" + fieldCTNotice
}

func parseFieldOptions(args []string) (fieldOptions, error) {
	if len(args) == 0 {
		return fieldOptions{}, nil
	}
	if (len(args) != 2 && len(args) != 3) || args[0] != "--https" ||
		(len(args) == 3 && args[2] != "--ipv6") || !validFieldDomain(args[1]) {
		return fieldOptions{}, errors.New("expected --https LOWERCASE_DOMAIN [--ipv6] for Scheme C")
	}
	return fieldOptions{domain: args[1], ipv6: len(args) == 3}, nil
}

// Require a canonical ASCII DNS name (including A-labels for IDNs).
// No URLs, literal IPs, official Tailnet names or user-controlled ports.
func validFieldDomain(domain string) bool {
	if len(domain) > 253 || domain != strings.ToLower(domain) ||
		domain == "ts.net" || strings.HasSuffix(domain, ".ts.net") {
		return false
	}
	labels := strings.Split(domain, ".")
	if len(labels) < 2 || strings.Trim(labels[len(labels)-1], "0123456789") == "" {
		return false
	}
	for _, label := range labels {
		if !ingest.ValidHost(label) {
			return false
		}
	}
	return true
}

func validFieldIP(ip netip.Addr) bool {
	return !ip.Is4In6() && protocol.IsTailnetIP(ip)
}

func fieldNetwork(ip netip.Addr) string {
	if ip.Is6() {
		return "tcp6"
	}
	return "tcp4"
}

func fieldTarget(ns protocol.NamespaceBinding, dst netip.Addr) (netip.AddrPort, error) {
	u := ingest.Target(ns)
	if !validFieldIP(dst) || u == nil {
		return netip.AddrPort{}, errFieldPair
	}
	target := netip.AddrPortFrom(dst, fieldPort)
	switch ns.Channel {
	case protocol.TransportModeSchemeATailnetHTTP:
		if dst.Is4() && ns.ServerURL == "http://"+target.String() {
			return target, nil
		}
	case protocol.TransportModeSchemeCPublicDomainHTTPS:
		if validFieldDomain(u.Hostname()) && ns.ServerURL == "https://"+u.Hostname()+":8080" {
			return target, nil
		}
	}
	return netip.AddrPort{}, errFieldPair
}
