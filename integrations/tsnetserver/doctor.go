package main

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/diagnostics"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

// Browser DNS is opt-in. Its answers must never be used by the SDK dialer.
func browserCheck(ips []netip.Addr, expected netip.Addr, err error) string {
	if err != nil || len(ips) == 0 {
		return "unresolved: check Split DNS and possible rebinding protection for this name only"
	}
	var other, family bool
	for _, a := range ips {
		ip := a.Unmap()
		if protocol.IsFakeIP(ip) {
			return "FakeIP: check the DNS filter for this hostname"
		}
		if ip.BitLen() != expected.BitLen() {
			family = true
			continue
		}
		if ip != expected {
			other = true
		}
	}
	if other {
		return "address mismatch: check the hostname's Split DNS record before using a browser"
	}
	if family {
		return "different address family: verify the browser route and the additional server address"
	}
	return "matches the paired address in the system resolver. A browser can use a separate resolver"
}

func doctorFailure(err error) error {
	var host x509.HostnameError
	var root x509.UnknownAuthorityError
	var cert x509.CertificateInvalidError
	switch {
	case errors.As(err, &host):
		return errors.New("TLS name mismatch. Check the configured hostname and certificate SAN")
	case errors.As(err, &root):
		return errors.New("untrusted TLS chain. Check the full public certificate chain and system roots")
	case errors.As(err, &cert):
		return errors.New("invalid TLS certificate. Check validity dates, server usage and the system clock")
	case errors.Is(err, errPinnedRoute):
		return errors.New("route mismatch. Check the Tailscale interface, address family and route")
	case errors.Is(err, sdk.ErrPeerVerificationFailed):
		return errors.New("identity not verified. Check the current Tailnet, local identity and expected server node ID")
	case errors.Is(err, sdk.ErrRedirectBlocked):
		return errors.New("unexpected redirect. Check the paired server origin")
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return errors.New("check interrupted or timed out. Verify the private route and service")
	default:
		return errors.New("cannot reach verified private service. Check access policy, listener and route")
	}
}

// Use the same pinned route and TLS policy as the paired client. No reader
// or writer credential is sent. Additional writers use their existing
// anonymous server challenge and never request the administrator page.
func doctor(ctx context.Context, policy sdk.DialPolicyConfig, writer, dns bool, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	ip, err := protocol.ValidateServerTailnetIP(policy.ServerTailnetIP)
	if err != nil || policy.VerifyTailnetPeer == nil || !ingest.ValidID(policy.ExpectedServerNodeID) ||
		(policy.TransportMode != protocol.TransportModeSchemeATailnetHTTP && policy.TransportMode != protocol.TransportModeSchemeCPublicDomainHTTPS) {
		return errProfile
	}
	client, err := sdk.NewVerifiedHTTPClient(policy)
	if err != nil {
		return errProfile
	}
	defer client.CloseIdleConnections()
	scheme := "A"
	if policy.TransportMode == protocol.TransportModeSchemeCPublicDomainHTTPS {
		scheme = "C"
	}
	if dns && scheme != "C" {
		return errors.New("browser DNS check applies only to Scheme C")
	}
	if err := policy.VerifyTailnetPeer(ctx, ip, policy.ExpectedServerNodeID); err != nil {
		return doctorFailure(err)
	}
	if dns {
		lookup, stop := context.WithTimeout(ctx, 4*time.Second)
		ips, err := net.DefaultResolver.LookupNetIP(lookup, "ip", client.BaseURL.Hostname())
		stop()
		if _, writeErr := fmt.Fprintf(out, "Browser DNS: %s. The pinned client does not use these answers.\n", browserCheck(ips, ip, err)); writeErr != nil {
			return writeErr
		}
	}
	if !writer {
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, client.BaseURL.String(), nil)
		if err != nil {
			return errProfile
		}
		resp, err := client.HTTPClient.Do(req)
		if err != nil {
			return doctorFailure(err)
		}
		if resp.Body.Close() != nil || resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/html; charset=utf-8" || resp.Header.Get("X-Frame-Options") != "DENY" {
			return errors.New("verified peer reached but private dashboard unavailable. Check the listener, reader permission and embedded assets")
		}
	}
	if ctx.Err() != nil {
		return doctorFailure(ctx.Err())
	}
	family := "IPv4"
	if ip.Is6() {
		family = "IPv6"
	}
	_, err = fmt.Fprintf(out, "Scheme %s, %s. Pinned private route and server identity verified. No account or telemetry credential sent.\n", scheme, family)
	return err
}

func selectedDiagnostics(ctx context.Context, policy sdk.DialPolicyConfig, c liteCredential, sel readSelection, out io.Writer) error {
	if c.Role != "reader" {
		return errProfile
	}
	var d diagnostics.Report
	if !readPinnedJSON(ctx, policy, c.Token, sel.prefix+"diagnostics", http.StatusOK, &d) {
		return errLinks
	}
	return printDiagnosis(d, sel.ns, out)
}

func printDiagnosis(d diagnostics.Report, ns protocol.NamespaceBinding, out io.Writer) error {
	if d.At.IsZero() || d.Version != diagnostics.RuleVersion || d.Findings == nil {
		return errLinks
	}
	states := map[string]string{"waiting": "Awaiting first sample", "report_silent": "Collector silent. VPN status unknown", "check_clock": "Check clock and sample time", "sample_stale": "Sample stale. Delivery still current", "observed": "Fresh passive sample"}
	state, ok := states[d.State]
	if !ok || d.State != "observed" && len(d.Findings) > 0 {
		return errLinks
	}
	seen := make(map[string]bool)
	for _, f := range d.Findings {
		if f.Rule != "R15" || f.Version != d.Version || f.Source != ns.LocalNodeID || !ingest.ValidID(f.Target) || seen[f.Target] ||
			f.Monitor != (f.Target == ns.ServerNodeID) || f.Start.IsZero() || !f.End.Equal(f.Start) || f.Until == nil || !d.At.Before(*f.Until) ||
			f.Until.Sub(d.At) > time.Minute || f.Confidence != "high" || f.Action != "check_reauthentication" ||
			len(f.Evidence) != 1 || f.Evidence[0].Field != "key_expired" || !f.Evidence[0].At.Equal(f.Start) {
			return errLinks
		}
		seen[f.Target] = true
	}
	if _, err := fmt.Fprintf(out, "%s at %s (%s). End-to-end reachability and RTT unknown.\n", state, d.At.UTC().Format(time.RFC3339), diagnostics.RuleVersion); err != nil {
		return err
	}
	if len(seen) > 0 {
		_, err := fmt.Fprintf(out, "R15: %d expired node keys (high confidence). Check authentication on the affected devices. See the private dashboard for evidence.\n", len(seen))
		return err
	}
	return nil
}
