//go:build linux && integration && observer_web

package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

const (
	batchPath = "/api/v1/telemetry/batch"
	webPath   = "/api/web/v1/"
)

type browser struct {
	State       string `json:"state"`
	ReadOnly    bool   `json:"read_only"`
	CSRF        string `json:"csrf"`
	Fingerprint string `json:"fingerprint"`
}

// The local check sends synthetic traffic only to the fixed same-host
// listener. Edge checks always use HTTPS and the platform trust store.
func checkRoutes(ctx context.Context, d *testData, edge bool) error {
	if edge && (!d.WebOn || !d.TelemetryOn) {
		return errCheck
	}
	if d.Web.Host == d.Telemetry.Host || !protocol.ValidTunnelHost(d.Web.Host) || !protocol.ValidTunnelHost(d.Telemetry.Host) {
		return errCheck
	}
	tr := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, DisableCompression: true, MaxResponseHeaderBytes: 16 << 10, MaxIdleConns: 2}
	defer tr.CloseIdleConnections()
	dial := &net.Dialer{Timeout: 5 * time.Second}
	scheme := "https://"
	if !edge {
		scheme = "http://"
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			for _, ep := range []server.OriginEndpoint{d.Web, d.Telemetry} {
				if ep.Host+":80" == addr && ep.Listen.Addr().Is4() && ep.Listen.Addr().IsPrivate() {
					return dial.DialContext(ctx, "tcp4", ep.Listen.String())
				}
			}
			return nil, errCheck
		}
	} else {
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil || port != "443" || host != d.Web.Host && host != d.Telemetry.Host {
				return nil, errCheck
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
			if err != nil || len(ips) == 0 {
				return nil, errCheck
			}
			for _, ip := range ips {
				if !ip.IsGlobalUnicast() || ip.IsPrivate() || protocol.IsTailnetIP(ip) || protocol.IsFakeIP(ip) {
					return nil, errCheck
				}
			}
			return dial.DialContext(ctx, "tcp4", netip.AddrPortFrom(ips[0].Unmap(), 443).String())
		}
	}
	client := &http.Client{Transport: tr, Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var session browser
	var cookie *http.Cookie
	step := "initial"
	call := func(ep server.OriginEndpoint, path string, body any, want int, into any, auth bool) error {
		method := http.MethodGet
		var raw []byte
		if body != nil {
			method = http.MethodPost
			enc, err := json.Marshal(body)
			if err != nil {
				return err
			}
			raw = enc
			defer clear(raw)
		}
		req, err := http.NewRequestWithContext(ctx, method, scheme+ep.Host+path, bytes.NewReader(raw))
		if err != nil {
			return err
		}
		if !edge {
			req.Header.Set("X-Forwarded-Proto", "https")
		}
		req.Header.Set("Cache-Control", "no-store")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if ep == d.Web {
			req.Header.Set("X-Observer-Web", "1")
			if cookie != nil {
				req.AddCookie(cookie)
			}
			if body != nil {
				req.Header.Set("Origin", "https://"+ep.Host)
				req.Header.Set("X-CSRF-Token", session.CSRF)
			}
		} else if auth {
			req.Header.Set("Authorization", "Bearer "+d.Token)
		}
		res, err := client.Do(req)
		if err != nil {
			if want == 0 && !edge && errors.Is(err, syscall.ECONNREFUSED) {
				return nil
			}
			reason := "connection not confirmed"
			var dns *net.DNSError
			var cert *tls.CertificateVerificationError
			var roots x509.UnknownAuthorityError
			var timed net.Error
			switch {
			case errors.As(err, &dns):
				reason = "DNS lookup failed"
			case errors.As(err, &roots):
				reason = "unknown authority"
			case errors.As(err, &cert):
				reason = "certificate rejected"
			case errors.Is(err, errCheck):
				reason = "destination rejected"
			case errors.As(err, &timed) && timed.Timeout():
				reason = "request timed out"
			}
			fmt.Fprintln(os.Stderr, step, reason)
			return errCheck
		}
		data, readErr := io.ReadAll(io.LimitReader(res.Body, 1<<16))
		defer clear(data)
		if res.Body.Close() != nil || readErr != nil || len(data) >= 1<<16 || res.StatusCode != want {
			fmt.Fprintln(os.Stderr, step, "status", res.StatusCode)
			return errCheck
		}
		if edge && (res.TLS == nil || len(res.TLS.VerifiedChains) == 0 || res.TLS.ServerName != ep.Host) {
			return errCheck
		}
		if ep == d.Web && (path == webPath+"session" || path == webPath+"login") {
			var fresh *http.Cookie
			for _, c := range res.Cookies() {
				if c.Name == "__Host-observer_tunnel_web" && c.Secure && c.HttpOnly && c.SameSite == http.SameSiteStrictMode && c.Path == "/" && c.Domain == "" {
					if fresh != nil {
						return errCheck
					}
					fresh = c
				}
			}
			if fresh == nil || fresh.Value == "" || cookie != nil && fresh.Value == cookie.Value {
				return errCheck
			}
			cookie = fresh
		}
		if into != nil {
			return json.Unmarshal(data, into)
		}
		return nil
	}
	step = "web-session"
	if !d.WebOn {
		if call(d.Web, webPath+"session", nil, 0, nil, false) != nil {
			return errCheck
		}
	} else {
		if call(d.Web, webPath+"session", nil, 200, &session, false) != nil || session.State != "login" || !session.ReadOnly || session.Fingerprint != "" {
			return errCheck
		}
		step = "web-login"
		if call(d.Web, webPath+"login", map[string]string{"username": "viewer", "password": d.Password}, 200, &session, false) != nil || session.State != "authenticated" || !session.ReadOnly {
			return errCheck
		}
		step = "web-snapshot"
		var data struct {
			Collector struct {
				AgentID string `json:"agent_id"`
			} `json:"collector"`
		}
		if call(d.Web, webPath+"snapshot", nil, 200, &data, false) != nil || data.Collector.AgentID != "fixture" {
			return errCheck
		}
		step = "web-logout"
		if call(d.Web, webPath+"logout", map[string]string{}, 204, nil, false) != nil {
			return errCheck
		}
	}
	step = "telemetry"
	if !d.TelemetryOn {
		return call(d.Telemetry, batchPath, &d.Batch, 0, nil, false)
	}
	if call(d.Telemetry, batchPath, &d.Batch, 401, nil, false) != nil {
		return errCheck
	}
	if edge {
		return checkPublicSDK(ctx, d)
	}
	for range 2 {
		var ack protocol.BatchAck
		if call(d.Telemetry, batchPath, &d.Batch, 200, &ack, true) != nil || ack.IdempotencyKey != d.Batch.IdempotencyKey ||
			ack.BatchID != d.Batch.BatchID || ack.AckedThroughSeq != d.Batch.IdempotencyKey.Sequence || ack.ConflictCount != 0 {
			return errCheck
		}
	}
	return nil
}

// Only the private connection-failure signals are injected. The grant comes
// from the private handler, and the actual public SDK resolves and verifies
// the destination, sends compressed batches and checks the real responses.
func checkPublicSDK(ctx context.Context, d *testData) error {
	target := "https://" + d.Telemetry.Host
	control, err := sdk.NewFallbackController(sdk.FallbackPolicy{
		Enabled: true, AuthorizedPublicURL: target, HasBoundCredential: len(d.Token) == 64,
	})
	if err != nil {
		return errCheck
	}
	for n := 1; n <= 3; n++ {
		decision := control.RecordTailnetFailure(sdk.FailureNetworkUnreach)
		if (decision.Channel == sdk.ChannelAuthorizedPublicFallback) != (n == 3) {
			return errCheck
		}
	}
	policy := sdk.DialPolicyConfig{TransportMode: protocol.TransportModeTunnelPublicFallback,
		ServerBaseURL: target, PublicFallback: control, TailnetDialer: &net.Dialer{Timeout: 5 * time.Second}, Timeout: 12 * time.Second}
	client, err := sdk.NewVerifiedHTTPClient(policy)
	if err != nil {
		return errCheck
	}
	defer client.CloseIdleConnections()
	up, err := sdk.NewHTTPUploader(sdk.HTTPUploaderConfig{Client: client,
		Credentials: protocol.CredentialInput{Token: protocol.NewSecretString(d.Token)}, UseGzip: true})
	if err != nil {
		return errCheck
	}
	defer up.Scrub()
	for range 2 {
		ack, err := up.SendBatch(ctx, d.Batch)
		if err != nil {
			var rejection *sdk.UploadError
			if errors.As(err, &rejection) {
				fmt.Fprintln(os.Stderr, "telemetry status", rejection.StatusCode)
			} else {
				fmt.Fprintln(os.Stderr, "telemetry connection not confirmed")
			}
			return errCheck
		}
		if ack.SchemaVersion != d.Batch.SchemaVersion || ack.BatchID != d.Batch.BatchID ||
			ack.IdempotencyKey != d.Batch.IdempotencyKey || ack.AckedThroughSeq != d.Batch.IdempotencyKey.Sequence ||
			ack.ConflictCount != 0 || ack.AcceptedCount != 0 || ack.DuplicateCount != 0 || ack.QuarantinedCount != 0 {
			return errCheck
		}
	}
	control.RecordTailnetRecovered()
	if _, err := up.SendBatch(ctx, d.Batch); !errors.Is(err, sdk.ErrUntrustedTransport) {
		return errCheck
	}
	return nil
}
