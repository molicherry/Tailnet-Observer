package alerts

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// The operator provisions a single destination locally. The dashboard can
// consent to this exact pair, never choose a URL, path or port.
type Endpoint struct {
	host string
	ip   netip.Addr
}

var errDelivery = errors.New("alert delivery unavailable")

func globalPin(a netip.Addr) bool {
	if !a.Is4() || !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() {
		return false
	}
	b := a.As4()
	// Conservative whole-prefix exclusions. Include the shared CGN block,
	// special-purpose assignments, documentation, benchmark and future use.
	switch b[0] {
	case 0:
		return false
	case 100:
		return b[1] < 64 || b[1] >= 128
	case 192:
		return !(b[1] == 0 && (b[2] == 0 || b[2] == 2) || b[1] == 31 && b[2] == 196 || b[1] == 52 && b[2] == 193 || b[1] == 88 && b[2] == 99 || b[1] == 175 && b[2] == 48)
	case 198:
		return !(b[1] == 18 || b[1] == 19 || b[1] == 51 && b[2] == 100)
	case 203:
		return !(b[1] == 0 && b[2] == 113)
	}
	return b[0] < 224
}

func NewEndpoint(host, ip string) (*Endpoint, error) {
	a, err := netip.ParseAddr(ip)
	if err != nil || !globalPin(a) || len(host) < 4 || len(host) > 253 || !strings.Contains(host, ".") || host != protocol.RedactSecrets(host) {
		return nil, ErrInvalid
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if len(label) < 1 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' || strings.Trim(label, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
			return nil, ErrInvalid
		}
	}
	top := labels[len(labels)-1]
	if len(top) < 2 || strings.Trim(top, "abcdefghijklmnopqrstuvwxyz") != "" {
		return nil, ErrInvalid
	}
	for _, suffix := range []string{".local", ".localhost", ".ts.net", ".internal", ".onion", ".arpa", ".invalid", ".test", ".example"} {
		if strings.HasSuffix(host, suffix) {
			return nil, ErrInvalid
		}
	}
	return &Endpoint{host: host, ip: a}, nil
}

func (e *Endpoint) Host() string {
	if e == nil {
		return ""
	}
	return e.host
}
func (e *Endpoint) Fingerprint() string {
	if e == nil {
		return ""
	}
	return Subject("https:443/observer/events", e.host, e.ip.String())
}

func (e *Endpoint) Send(ctx context.Context, list []Notice) error {
	if e == nil || !globalPin(e.ip) {
		return ErrInvalid
	}
	var dial net.Dialer
	return e.deliver(ctx, list, dial.DialContext, &tls.Config{ServerName: e.host, MinVersion: tls.VersionTLS12})
}

func (e *Endpoint) deliver(ctx context.Context, list []Notice, connect func(context.Context, string, string) (net.Conn, error), tlsConfig *tls.Config) error {
	if len(list) == 0 || len(list) > 16 {
		return ErrInvalid
	}
	for _, v := range list {
		if !(Key{v.Rule, e.Fingerprint()}).valid() || v.State != "opened" && v.State != "recovered" || v.Count < 1 || v.Count > Capacity {
			return ErrInvalid
		}
	}
	raw, err := json.Marshal(struct {
		Version string   `json:"version"`
		Counts  []Notice `json:"counts"`
	}{Version, list})
	if err != nil || len(raw) > 2048 {
		return ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+e.host+"/observer/events", bytes.NewReader(raw))
	if err != nil {
		return ErrInvalid
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Observer")
	// One transport per delivery. No resolver, environment proxy, redirects,
	// reusable connection, automatic decompression, cookie jar or body reads.
	tr := &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 8192,
		TLSClientConfig: tlsConfig, TLSHandshakeTimeout: 2 * time.Second,
		DialContext: func(c context.Context, network, target string) (net.Conn, error) {
			if network != "tcp" || target != net.JoinHostPort(e.host, "443") {
				return nil, ErrInvalid
			}
			return connect(c, "tcp4", netip.AddrPortFrom(e.ip, 443).String())
		}}
	defer tr.CloseIdleConnections()
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return errDelivery
	}
	if resp.Body.Close() != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errDelivery
	}
	return nil
}
