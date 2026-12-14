package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/diagnostics"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

func TestBrowserFindings(t *testing.T) {
	ip := netip.MustParseAddr("100.64.0.3")
	for _, tc := range []struct {
		answers []netip.Addr
		want    string
	}{
		{nil, "unresolved"}, {[]netip.Addr{ip}, "matches"},
		{[]netip.Addr{ip, netip.MustParseAddr("::ffff:198.18.0.2")}, "FakeIP"},
		{[]netip.Addr{ip, netip.MustParseAddr("100.64.0.4")}, "mismatch"},
		{[]netip.Addr{netip.MustParseAddr("fd7a:115c:a1e0::1")}, "family"},
	} {
		v := browserCheck(tc.answers, ip, nil)
		if !strings.Contains(v, tc.want) || strings.Contains(v, "100.64.") {
			t.Fatalf("unexpected DNS classification %q", v)
		}
	}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{x509.HostnameError{Host: "hidden"}, "name mismatch"},
		{x509.UnknownAuthorityError{}, "chain"},
		{x509.CertificateInvalidError{}, "validity"},
		{errPinnedRoute, "route mismatch"},
		{sdk.ErrPeerVerificationFailed, "identity"},
		{context.DeadlineExceeded, "timed out"},
		{sdk.ErrRedirectBlocked, "redirect"},
		{errors.New("hidden"), "cannot reach"},
	} {
		report := doctorFailure(fmt.Errorf("hidden: %w", tc.err)).Error()
		if !strings.Contains(report, tc.want) || strings.Contains(report, "hidden") {
			t.Fatal(report)
		}
	}
}

func TestPrivateDoctorWithoutCredentials(t *testing.T) {
	policy, d, _ := pinnedFixture(t)
	if err := doctor(t.Context(), policy, false, true, io.Discard); err == nil {
		t.Fatal("DNS permitted for Scheme A")
	}
	done := make(chan error, 1)
	d.open = func(ctx context.Context, src netip.Addr, dst netip.AddrPort) (net.Conn, error) {
		cl, sv := net.Pipe()
		go func() {
			defer sv.Close()
			if err := sv.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				done <- err
				return
			}
			req, err := http.ReadRequest(bufio.NewReader(sv))
			if err != nil {
				done <- err
				return
			}
			if req.Method != "HEAD" || req.URL.Path != "/" || req.Host != dst.String() || req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" {
				done <- errors.New("unexpected doctor request")
				return
			}
			_, err = io.WriteString(sv, "HTTP/1.1 200 OK\r\nContent-Type: text/html; charset=utf-8\r\nX-Frame-Options: DENY\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			done <- err
		}()
		return cl, nil
	}
	var out bytes.Buffer
	if err := doctor(t.Context(), policy, false, false, &out); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Scheme A") || strings.Contains(out.String(), "100.64.") {
		t.Fatal("result not redacted")
	}
	policy.ExpectedServerNodeID = "different"
	if err := doctor(t.Context(), policy, false, false, io.Discard); err == nil {
		t.Fatal("accepted identity drift")
	}
}

func TestDiagnosticSummary(t *testing.T) {
	now := time.Now().UTC()
	until := now.Add(time.Minute)
	ns := protocol.NamespaceBinding{LocalNodeID: "local", ServerNodeID: "server"}
	r := diagnostics.Evaluate(diagnostics.Snapshot{Source: diagnostics.Presence{Node: "local"}, Captured: &now, Received: &now, FreshUntil: &until, ReportingUntil: &until, Peers: []diagnostics.Presence{{Node: "hidden", Expired: true}}}, now)
	var out bytes.Buffer
	if err := printDiagnosis(r, ns, &out); err != nil || !strings.Contains(out.String(), "R15: 1") || strings.Contains(out.String(), "hidden") {
		t.Fatal("invalid summary", err)
	}
	for _, mutate := range []func(*diagnostics.Report){
		func(d *diagnostics.Report) { d.Version = "future" }, func(d *diagnostics.Report) { d.State = "waiting" },
		func(d *diagnostics.Report) { d.Findings[0].Source = "other" }, func(d *diagnostics.Report) { d.Findings[0].Until = &now },
	} {
		v := r
		v.Findings = append([]diagnostics.Finding{}, r.Findings...)
		mutate(&v)
		out.Reset()
		if printDiagnosis(v, ns, &out) == nil || out.Len() != 0 {
			t.Fatal("invalid or unrelated report printed")
		}
	}
}
