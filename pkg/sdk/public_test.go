package sdk

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const uploadOrigin = "https://upload.example.test"

func approved(t *testing.T) *FallbackController {
	t.Helper()
	f, err := NewFallbackController(FallbackPolicy{Enabled: true, AuthorizedPublicURL: uploadOrigin, HasBoundCredential: true})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestOnlyConsecutiveUnreachablePermitsFallback(t *testing.T) {
	for _, failure := range []FailureKind{FailureNone, FailureAuthRejected, FailureConflict, FailureServerTransient, "tls", "429", "timeout", ""} {
		f := approved(t)
		f.RecordTailnetFailure(FailureNetworkUnreach)
		f.RecordTailnetFailure(FailureNetworkUnreach)
		if f.RecordTailnetFailure(failure).Channel != ChannelVerifiedTailnet {
			t.Fatal(failure)
		}
		for i := 0; i < 2; i++ {
			if f.RecordTailnetFailure(FailureNetworkUnreach).SwitchedToFallback {
				t.Fatal("did not reset", failure)
			}
		}
		if !f.RecordTailnetFailure(FailureNetworkUnreach).SwitchedToFallback || !f.permits(uploadOrigin) {
			t.Fatal("third failure")
		}
		if d := f.RecordTailnetFailure(FailureNetworkUnreach); d.SwitchedToFallback || d.Channel != ChannelAuthorizedPublicFallback {
			t.Fatal(d)
		}
		if f.RecordTailnetFailure(failure).Channel != ChannelVerifiedTailnet || f.permits(uploadOrigin) {
			t.Fatal("did not revoke")
		}
	}
	f := approved(t)
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Go(func() {
			for j := 0; j < 100; j++ {
				f.RecordTailnetFailure(FailureNetworkUnreach)
				f.permits(uploadOrigin)
				f.RecordTailnetRecovered()
			}
		})
	}
	wg.Wait()
	if f.ActiveChannel() != ChannelVerifiedTailnet {
		t.Fatal("recovery")
	}
}

func TestPublicRequestIsPinnedAndSinglePurpose(t *testing.T) {
	for _, raw := range []string{uploadOrigin + "/", uploadOrigin + ":443", uploadOrigin + "?x", uploadOrigin + "#", uploadOrigin + "/api", "https://a@upload.example.test", "https://127.0.0.1", "https://x.ts.net", "https://UPPER.test", " " + uploadOrigin} {
		if _, err := NewFallbackController(FallbackPolicy{Enabled: true, AuthorizedPublicURL: raw, HasBoundCredential: true}); err == nil {
			t.Fatalf("allowed %q", raw)
		}
	}
	f := approved(t)
	calls := 0
	blocked := errors.New("synthetic stop")
	cfg := DialPolicyConfig{TransportMode: protocol.TransportModeTunnelPublicFallback, ServerBaseURL: uploadOrigin, PublicFallback: f,
		TailnetDialer: funcDialer(func(ctx context.Context, network, address string) (net.Conn, error) { calls++; return nil, blocked })}
	if _, err := NewVerifiedHTTPClient(cfg); err == nil {
		t.Fatal("unconfirmed failures")
	}
	for i := 0; i < 3; i++ {
		f.RecordTailnetFailure(FailureNetworkUnreach)
	}
	// Construct a synthetic global-unicast answer. All dialing is intercepted.
	answers := []netip.Addr{netip.AddrFrom16([16]byte{0x20, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1})}
	cfg.ResolveHost = func(ctx context.Context, host string) ([]netip.Addr, error) { return answers, nil }
	c, err := NewVerifiedHTTPClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseIdleConnections()
	send := func(raw, host string) error {
		t.Helper()
		r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, raw, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		if host != "" {
			r.Host = host
		}
		res, err := c.HTTPClient.Do(r)
		if res != nil {
			if e := res.Body.Close(); e != nil {
				t.Fatal(e)
			}
		}
		return err
	}
	for _, path := range []string{"/", "/api/v1/agents/register", defaultBatchPath + "?", defaultBatchPath + "#x", "/api/v1/telemetry/%62atch"} {
		if !errors.Is(send(uploadOrigin+path, ""), ErrUntrustedTransport) {
			t.Fatal(path)
		}
	}
	if !errors.Is(send(uploadOrigin+defaultBatchPath, "other.example.test"), ErrUntrustedTransport) {
		t.Fatal("host")
	}
	for _, ip := range []string{"127.0.0.1", "169.254.169.254", "100.64.0.1", "::1", "10.10.0.1", "192.168.0.1", "172.17.0.1", "198.18.0.2", "::ffff:127.0.0.1", "fe80::2", "64:ff9b::1", "fd00::2", "192.0.2.1", "2001:db8::1"} {
		answers = append(answers[:1:1], netip.MustParseAddr(ip))
		if send(uploadOrigin+defaultBatchPath, "") == nil || calls != 0 {
			t.Fatal(ip)
		}
	}
	answers = answers[:1]
	if !errors.Is(send(uploadOrigin+defaultBatchPath, ""), blocked) || calls != 1 {
		t.Fatal("expected exactly one intercepted public dial")
	}
	f.RecordTailnetRecovered()
	if !errors.Is(send(uploadOrigin+defaultBatchPath, ""), ErrUntrustedTransport) || calls != 1 {
		t.Fatal("stale channel")
	}
}
