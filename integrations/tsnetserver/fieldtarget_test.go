package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"net"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"tailscale.com/net/memnet"
)

func TestFieldOptions(t *testing.T) {
	const domain = "observer.example.com"
	for _, tc := range []struct {
		args []string
		want fieldOptions
	}{
		{nil, fieldOptions{}},
		{[]string{"--https", domain}, fieldOptions{domain: domain}},
		{[]string{"--https", domain, "--ipv6"}, fieldOptions{domain: domain, ipv6: true}},
	} {
		if got, err := parseFieldOptions(tc.args); err != nil || got != tc.want {
			t.Fatal("incorrect field mode")
		}
		msg := tc.want.summary()
		if strings.Contains(msg, domain) || strings.Contains(msg, "IPv6") != tc.want.ipv6 ||
			strings.Contains(msg, "IPv4") == tc.want.ipv6 || strings.Contains(msg, "(CT)") != (tc.want.domain != "") {
			t.Fatal("missing or unsafe transport summary")
		}
	}
	for _, args := range [][]string{
		{"--https"}, {"--ipv6"}, {"--https", ""}, {"--http", domain},
		{"--https", domain, "--ipv4"}, {"--https", domain, "--ipv6", "extra"},
	} {
		if _, err := parseFieldOptions(args); err == nil {
			t.Fatal("ambiguous mode accepted")
		}
	}
	for _, host := range []string{"user@" + domain, domain + "/", domain + ":443", domain + "#",
		"https://" + domain, domain + "?a", domain + ".", domain + "\n", "test.ts.net", "ts.net",
		"100.64.0.1", "fd7a:115c:a1e0::1", "[::1]", "198.18.0.1", "localhost", "not..valid",
		"a|b.cc", "a.-b", "*.example.com", "Observer.example.com", strings.Repeat("a", 64) + ".org",
		strings.Repeat("abc.", 63) + "com"} {
		if _, err := parseFieldOptions([]string{"--https", host}); err == nil || strings.Contains(err.Error(), host) {
			t.Fatal("invalid domain accepted or logged")
		}
	}
}

func TestFieldPairBindsTransportAndDomain(t *testing.T) {
	const domain = "observer.example.com"
	src := liveNode{"sender", "tn", netip.MustParseAddr("100.64.0.2")}
	dst := liveNode{"server", "tn", netip.MustParseAddr("100.64.0.1")}
	request, finish, err := startFieldPair(src, domain)
	if err != nil {
		t.Fatal(err)
	}
	hello, err := validateFieldRequest(request)
	if err != nil || hello.domain != domain || hello.node != src {
		t.Fatal("invalid C request")
	}
	response, pair, err := acceptFieldPair(request, dst)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := finish(response); err != nil || got != pair ||
		pair.ns.ServerURL != "https://"+domain+":8080" || pair.ns.Channel != protocol.TransportModeSchemeCPublicDomainHTTPS {
		t.Fatal("mismatched binding")
	}
	reply, err := parseFieldLine(response, linuxPrefix, request)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "other.example.com"} {
		if _, err := finish(publicLine(linuxPrefix, dst, reply.key, request, name)); err == nil {
			t.Fatal("accepted a substituted transport or domain")
		}
		changed := publicLine(windowsPrefix, src, hello.key, "", name)
		if _, err := finish(publicLine(linuxPrefix, dst, reply.key, changed, domain)); err == nil {
			t.Fatal("accepted response to a modified request")
		}
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(request, windowsPrefix))
	if err != nil || !strings.HasPrefix(string(raw), "!C1|"+domain+"|") {
		t.Fatal("C extension missing")
	}
	for _, extension := range []string{"!C2|" + domain + "|", "!C1||", "!C1|100.64.0.1|", "!C1|"} {
		tampered := extension + strings.TrimPrefix(string(raw), "!C1|"+domain+"|")
		if _, err := validateFieldRequest(windowsPrefix + base64.RawURLEncoding.EncodeToString([]byte(tampered))); err == nil {
			t.Fatal("accepted invalid transport extension")
		}
	}
	dst.ip = netip.MustParseAddr("fd7a:115c:a1e0::1")
	if _, _, err := acceptFieldPair(request, dst); err == nil {
		t.Fatal("accepted cross-family pairing")
	}
}

// Substitute only the tsnet listener. Exercise the real session, including
// its TLS wrapper, committed-snapshot guard and listener/database reopen.
type fieldMemoryHost struct {
	inMemoryDialer
	listens int
}

func (h *fieldMemoryHost) Listen(network, addr string) (net.Listener, error) {
	if network != "tcp6" || addr != "[fd7a:115c:a1e0::1]:8080" {
		return nil, errors.New("unexpected listener")
	}
	h.listens++
	ln := memnet.Listen(addr)
	h.current.Store(ln)
	return ln, nil
}

func TestFieldSessionReopensWithTLS(t *testing.T) {
	const domain = "observer.example.com"
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	src := liveNode{"sender", "tn", netip.MustParseAddr("fd7a:115c:a1e0::2")}
	dst := liveNode{"server", "tn", netip.MustParseAddr("fd7a:115c:a1e0::1")}
	request, finish, err := startFieldPair(src, domain)
	if err != nil {
		t.Fatal(err)
	}
	response, p, err := acceptFieldPair(request, dst)
	if err != nil {
		t.Fatal(err)
	}
	client, err := finish(response)
	if err != nil || client != p {
		t.Fatal("IPv6 pairing failed")
	}
	host := new(fieldMemoryHost)
	s := &liveSession{ts: host, path: filepath.Join(t.TempDir(), "test.sqlite"), ip: dst.ip,
		grant: server.PrivateConfig{
			Namespace: p.ns, AgentID: p.agentID, ReaderNodeID: src.id,
			AgentDigest: sha256.Sum256([]byte(p.writer)), ReaderDigest: sha256.Sum256([]byte(p.reader)),
			WhoIs: func(context.Context, string) (string, error) { return src.id, nil },
		},
	}
	if err := s.start(ctx); err == nil || host.listens != 0 {
		t.Fatal("missing TLS allowed a plaintext listener")
	}
	cert, roots := newFieldTestCert(t, domain, false)
	s.tls = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	if err := s.start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := s.close(); err != nil {
			t.Error(err)
		}
	}()
	node, err := lite.ParseStatus([]byte(`{"BackendState":"Running","Self":{"ID":"sender","TailscaleIPs":["fd7a:115c:a1e0::2"]}}`), src.tailnet)
	if err != nil {
		t.Fatal(err)
	}
	policy := sdk.DialPolicyConfig{
		ServerBaseURL: client.ns.ServerURL, TransportMode: client.ns.Channel, ExpectedServerNodeID: dst.id,
		ServerTailnetIP: dst.ip.String(), RootCAs: roots, TailnetDialer: host,
		VerifyTailnetPeer: func(_ context.Context, ip netip.Addr, id string) error {
			if ip != dst.ip || id != dst.id {
				return sdk.ErrPeerVerificationFailed
			}
			return nil
		},
	}
	restart := func(c context.Context) error { return restartFieldHost(c, s) }
	if err := checkSnapshot(ctx, policy, client.ns, client.agentID, client.writer, client.reader, restart, node); err != nil || host.listens != 2 {
		t.Fatalf("HTTPS reopen failed, listeners %d, error %v", host.listens, err)
	}
}
