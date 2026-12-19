package embedded

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

func TestEmbeddedFallbackPolicyAndIsolation(t *testing.T) {
	c := Config{Server: "https://private.example.com", PublicFallbackEnabled: true, PublicFallbackURL: "https://upload.example.com"}
	host, err := fallbackHost(c)
	if err != nil || host != "upload.example.com" {
		t.Fatal("explicit backup", err)
	}
	for _, u := range []string{"", "http://upload.example.com", "https://private.example.com", "https://upload.example.com/", "https://user@upload.example.com", "https://upload.example.com?path", "https://upload.example.com:443", "https://100.64.0.1", "https://node.ts.net", "https://localhost", "https://UPLOAD.example.com"} {
		bad := c
		bad.PublicFallbackURL = u
		if _, err := fallbackHost(bad); err == nil {
			t.Fatal("unbound destination")
		}
	}
	c.PublicFallbackEnabled = false
	if _, err := fallbackHost(c); err == nil {
		t.Fatal("implicit activation")
	}
	dir := t.TempDir()
	// The Windows temp path can use different casing than the directory on
	// disk. Keep the caller's spelling as input and check the canonical output.
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal("resolve test directory", err)
	}
	wantDir := filepath.Join(real, "observer-private")
	agent := "ec-0123456789abcdef0123456789abcdef"
	// Unlike a case-only spelling, an 8.3 alias must not be accepted as
	// a writer's state directory. Check that boundary before testing routing.
	if runtime.GOOS == "windows" && !strings.EqualFold(dir, real) {
		if got, err := queueForHost(dir, agent, host); !errors.Is(err, ingest.ErrEmbeddedBinding) || got != "" {
			t.Fatal("noncanonical state directory accepted")
		}
		dir = real
	}
	seen := map[string]bool{}
	for _, h := range []string{"", host, "changed.example.com"} {
		path, err := queueForHost(dir, agent, h)
		if err != nil {
			t.Fatal("select queue", err)
		}
		if filepath.Dir(path) != wantDir {
			t.Fatal("queue outside canonical private directory")
		}
		if seen[path] {
			t.Fatal("different destinations shared a queue")
		}
		if again, err := queueForHost(real, agent, h); err != nil || again != path {
			t.Fatal("same destination changed queue after path normalization", err)
		}
		seen[path] = true
	}
}

func TestEmbeddedProtectedRouteNoImplicitSocket(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	var guards atomic.Int32
	deny := func(syscall.RawConn) error { guards.Add(1); return errors.New("synthetic private failure") }
	for _, value := range []string{"127.0.0.1", "100.64.0.1", "198.18.0.1", "169.254.1.2", "::1", "::ffff:192.0.2.1"} {
		u := ProtectedUnderlay(func(context.Context) (netip.Addr, func(syscall.RawConn) error) {
			return netip.MustParseAddr(value), deny
		})
		if d, res, err := u.network(ctx); d != nil || res != nil || !errors.Is(err, errProtection) {
			t.Fatal("unsafe DNS")
		}
	}
	u := ProtectedUnderlay(func(context.Context) (netip.Addr, func(syscall.RawConn) error) {
		return netip.MustParseAddr("192.0.2.1"), deny
	})
	d, res, err := u.network(ctx)
	if err != nil || d == nil || res == nil {
		t.Fatal("protected pair", err)
	}
	for _, addr := range []string{"upload.example.com:443", "127.0.0.1:443", "[::1]:443", "100.64.0.20:443", "198.18.0.1:443", "192.0.2.2:443", "10.0.0.1:443", "169.254.169.254:443"} {
		if conn, err := d.DialContext(ctx, "tcp", addr); conn != nil || !errors.Is(err, errProtection) {
			t.Fatal("forbidden literal")
		}
	}
	if guards.Load() != 0 {
		t.Fatal("touched host before address validation")
	}
	// Only explicitly synthetic loopback endpoints are used. A failure from
	// the immediate control must propagate before the OS connects.
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := l.Close(); err != nil {
			t.Error(err)
		}
	}()
	dst := netip.MustParseAddrPort(l.Addr().String())
	for _, network := range []string{"tcp", "udp"} {
		if c, err := d.(protectedDialer).connect(ctx, network, dst); c != nil || err != errProtection {
			t.Fatal("failed protection was ignored")
		}
	}
	if guards.Load() != 2 {
		t.Fatal("missing protection attempt", guards.Load())
	}
	allowed := protectedDialer{protect: func(raw syscall.RawConn) error { return raw.Control(func(uintptr) { guards.Add(1) }) }}
	conn, err := allowed.connect(ctx, "tcp", dst)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil || guards.Load() != 3 {
		t.Fatal("unverified connect", err)
	}
}

type testPrivateFailure struct {
	*testCore
	failure error
	revoke  bool
}

func (a *testPrivateFailure) Dial(context.Context, string, string) (net.Conn, error) {
	a.badPeer.Store(a.revoke)
	return nil, a.failure
}

func TestEmbeddedPinnedChallengeClassification(t *testing.T) {
	ns := protocol.NamespaceBinding{ServerURL: "http://100.64.0.1:8080", ServerNodeID: "server", TailnetID: "network", Channel: protocol.TransportModeSchemeATailnetHTTP}
	token, g, err := ingest.IssueEmbedded(ns, "100.64.0.1", "phone")
	if err != nil {
		t.Fatal(err)
	}
	defer token.Clear()
	defer g.Bearer.Clear()
	for _, row := range []struct {
		err              error
		revoke, eligible bool
	}{
		{sdk.ErrTailnetUnreachable, false, true},
		{sdk.ErrTailnetUnreachable, true, false},
		{context.DeadlineExceeded, false, false},
		{errors.Join(sdk.ErrTailnetUnreachable, sdk.ErrPeerVerificationFailed), false, false},
		{errors.New("unclassified connection error"), false, false},
	} {
		a := &testPrivateFailure{&testCore{pin: g.Address}, row.err, row.revoke}
		client, err := sdk.NewVerifiedHTTPClient(privatePolicy(a, g))
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.HTTPClient.Get(ns.ServerURL)
		client.CloseIdleConnections()
		if errors.Is(err, sdk.ErrTailnetUnreachable) != row.eligible || errors.Is(err, sdk.ErrPeerVerificationFailed) == row.eligible {
			t.Fatal("wrong failure classification", err)
		}
	}
}
