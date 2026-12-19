package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"tailscale.com/net/memnet"
)

// Only the test client trusts this ephemeral issuer. No system trust changes.
func newFieldTestCert(t *testing.T, domain string, expired bool) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	newKey := func() *ecdsa.PrivateKey {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	now := time.Now()
	caKey, leafKey := newKey(), newKey()
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "In-memory field test issuer"},
		NotBefore: now.Add(-3 * time.Hour), NotAfter: now.Add(3 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	root, err := x509.ParseCertificate(rootDER)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(root)
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2), DNSNames: []string{domain},
		NotBefore: now.Add(-2 * time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if expired {
		leaf.NotAfter = now.Add(-time.Hour)
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, root, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: leafKey, Leaf: parsed}, roots
}

type fieldTestDialer struct {
	inMemoryDialer
	calls atomic.Int32
}

func (d *fieldTestDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	d.calls.Add(1)
	// memnet rejects any destination other than the exact listener address.
	return d.inMemoryDialer.DialContext(ctx, network, addr)
}

func TestFieldSchemeCRoundTrip(t *testing.T) {
	const domain = "observer.example.com"
	const writer, reader = "fake-writer", "fake-reader"
	_, settings := fixture()
	ns := settings.Namespace
	ns.Channel, ns.ServerURL = protocol.TransportModeSchemeCPublicDomainHTTPS, "https://"+domain+":8080"
	node, err := lite.ParseStatus([]byte(`{
		"BackendState":"Running","Self":{"ID":"sender","TailscaleIPs":["100.64.0.2","fd7a:115c:a1e0::2"]}
	}`), ns.TailnetID)
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{
		"IPv4", "IPv6", "peer rejected", "wrong SAN", "expired", "untrusted", "redirect to HTTP", "changed issuer after restart",
	} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			ip := netip.MustParseAddr("100.64.0.1")
			if scenario == "IPv6" {
				ip = netip.MustParseAddr("fd7a:115c:a1e0::1")
			}
			san := domain
			if scenario == "wrong SAN" {
				san = "other.example.com"
			}
			cert, roots := newFieldTestCert(t, san, scenario == "expired")
			if scenario == "untrusted" {
				roots = x509.NewCertPool()
			}
			d := new(fieldTestDialer)
			var checks, hellos, requests atomic.Int32
			policy := sdk.DialPolicyConfig{
				ServerBaseURL: ns.ServerURL, ExpectedServerNodeID: ns.ServerNodeID, TransportMode: ns.Channel,
				TailnetDialer: d, ServerTailnetIP: ip.String(), RootCAs: roots,
				ResolveHost: func(context.Context, string) ([]netip.Addr, error) {
					t.Error("explicit Tailnet address unexpectedly triggered DNS")
					return nil, errors.New("DNS unavailable")
				},
				VerifyTailnetPeer: func(_ context.Context, addr netip.Addr, id string) error {
					checks.Add(1)
					if addr != ip || id != ns.ServerNodeID {
						t.Error("incorrect target for peer verification")
					}
					if scenario == "peer rejected" {
						return sdk.ErrPeerVerificationFailed
					}
					return nil
				},
			}
			path := filepath.Join(t.TempDir(), "data.sqlite")
			start := func(pair tls.Certificate) func() {
				db, err := storage.Open(ctx, path)
				if err != nil {
					t.Fatal(err)
				}
				api, err := server.NewPrivateHandler(db, server.PrivateConfig{
					Namespace: ns, AgentID: settings.AgentID, ReaderNodeID: ns.LocalNodeID,
					AgentDigest: sha256.Sum256([]byte(writer)), ReaderDigest: sha256.Sum256([]byte(reader)),
					WhoIs: func(context.Context, string) (string, error) { return ns.LocalNodeID, nil },
				})
				if err != nil {
					t.Fatal(errors.Join(err, db.Close()))
				}
				handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests.Add(1)
					if r.TLS == nil || r.TLS.ServerName != domain || r.Host != domain+":8080" {
						t.Error("missing TLS or domain changed")
					}
					if scenario == "redirect to HTTP" {
						http.Redirect(w, r, "http://"+domain+":8080/forbidden", http.StatusTemporaryRedirect)
						return
					}
					api.ServeHTTP(w, r)
				})
				raw := memnet.Listen(netip.AddrPortFrom(ip, 8080).String())
				d.current.Store(raw)
				ln := tls.NewListener(raw, &tls.Config{
					MinVersion: tls.VersionTLS12,
					GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
						hellos.Add(1)
						if hello.ServerName != domain {
							t.Error("TLS SNI was not the configured domain")
						}
						return &pair, nil
					},
				})
				run, stop := context.WithCancel(ctx)
				done := make(chan error, 1)
				go func() { done <- serve(run, ln, handler) }()
				return func() {
					stop()
					if err := errors.Join(<-done, db.Close()); err != nil {
						t.Error(err)
					}
				}
			}
			closeCurrent := start(cert)
			defer func() { closeCurrent() }()
			var beforeHello, beforeHTTP int32
			restart := func(context.Context) error {
				closeCurrent()
				closeCurrent = func() {}
				beforeHello, beforeHTTP = hellos.Load(), requests.Load()
				if scenario == "changed issuer after restart" {
					cert, _ = newFieldTestCert(t, domain, false)
				}
				closeCurrent = start(cert)
				return nil
			}
			err := checkSnapshot(ctx, policy, ns, settings.AgentID, writer, reader, restart, node)
			if scenario == "IPv4" || scenario == "IPv6" {
				if err != nil || beforeHello == 0 || beforeHTTP == 0 || hellos.Load() <= beforeHello || requests.Load() <= beforeHTTP {
					t.Fatalf("missing verified TLS traffic before or after restart: %v", err)
				}
			} else {
				if err == nil || strings.Contains(err.Error(), domain) || strings.Contains(err.Error(), ip.String()) ||
					strings.Contains(err.Error(), writer) || strings.Contains(err.Error(), reader) {
					t.Fatal("expected a sanitized failure")
				}
				switch scenario {
				case "peer rejected":
					if checks.Load() != 1 || d.calls.Load() != 0 {
						t.Fatal("peer rejection must precede any connection")
					}
					return
				case "redirect to HTTP":
					if requests.Load() != 1 || hellos.Load() != 1 || !strings.Contains(err.Error(), "refused redirect") {
						t.Fatal("redirect was not rejected at the first HTTPS request")
					}
				case "changed issuer after restart":
					if beforeHTTP == 0 || requests.Load() != beforeHTTP || hellos.Load() != beforeHello+1 {
						t.Fatal("new TLS identity was not checked before sending the reader token")
					}
				default:
					if requests.Load() != 0 || hellos.Load() != 1 || !strings.Contains(err.Error(), "TLS certificate verification failed") {
						t.Fatal("certificate rejection must occur during TLS before HTTP credentials are sent")
					}
				}
			}
			if checks.Load() != d.calls.Load() || d.calls.Load() != hellos.Load() {
				t.Fatal("each dial must verify the peer and initiate TLS without plaintext retry")
			}
		})
	}
}
