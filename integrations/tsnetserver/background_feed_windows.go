//go:build windows && observer_windows_full

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sync"
	"time"

	wc "github.com/molicherry/Tailnet-Observer/internal/wincollector"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/tailscale/go-winio"
	"golang.org/x/sys/windows"
	"tailscale.com/client/local"
	"tailscale.com/paths"
)

// A Windows LocalAPI request by a different user can change the selected
// profile. Only the interactive, elevated setup uses that API. The service
// translates a fixed subset of reads into per-request local pipe frames.
const backgroundPipe = paths.WindowsProtectedPipePrefix + `TailnetObserver\Background-v1`
const backgroundWire = "OBG1"

var (
	errBackgroundUpgrade    = errors.New("background requires a compatible Full core")
	errBackgroundUnattended = errors.New("background requires unattended mode")
)

func checkBackgroundCapability(ctx context.Context, lc *local.Client) error {
	if lc == nil || ctx.Err() != nil {
		return wc.ErrSetup
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://local-tailscaled.sock/localapi/v0/observer/full", nil)
	if err != nil {
		return wc.ErrSetup
	}
	resp, err := lc.DoLocalRequest(req)
	if err != nil || resp == nil || resp.Body == nil {
		return wc.ErrSetup
	}
	if resp.Body.Close() != nil || resp.StatusCode != http.StatusOK || resp.Request == nil || resp.Request.URL == nil ||
		resp.Request.URL.String() != req.URL.String() || ctx.Err() != nil {
		return wc.ErrSetup
	}
	if v := resp.Header.Values("X-Observer-Background"); len(v) != 1 || v[0] != "1" {
		return errBackgroundUpgrade
	}
	p, err := lc.GetPrefs(ctx)
	if err != nil || p == nil || !p.WantRunning || p.LoggedOut {
		return wc.ErrSetup
	}
	if !p.ForceDaemon {
		return errBackgroundUnattended
	}
	return nil
}

func backgroundLocalReader(instance windowsfull.CollectorFeed, b wc.Binding) *local.Client {
	t := &backgroundTransport{binding: b}
	t.open = func(ctx context.Context) (net.Conn, error) {
		return winio.DialPipeAccessImpLevel(ctx, backgroundPipe, windows.GENERIC_READ|windows.FILE_WRITE_DATA, winio.PipeImpLevelIdentification)
	}
	t.verify = func(ctx context.Context, c net.Conn) bool {
		fd, ok := c.(interface{ Fd() uintptr })
		return ok && instance.OwnsPipe(ctx, windows.Handle(fd.Fd()))
	}
	return &local.Client{Transport: t, UseSocketOnly: true, OmitAuth: true}
}

type backgroundTransport struct {
	binding wc.Binding
	open    func(context.Context) (net.Conn, error)
	verify  func(context.Context, net.Conn) bool
}

func backgroundOp(r *http.Request, ip netip.Addr) byte {
	if r == nil || r.URL == nil || r.Method != http.MethodGet || r.Body != nil || r.ContentLength != 0 || len(r.TransferEncoding) != 0 ||
		r.Host != "local-tailscaled.sock" || r.URL.Host != r.Host || r.URL.Scheme != "http" || r.URL.User != nil || r.URL.Fragment != "" ||
		r.URL.Opaque != "" || r.URL.ForceQuery || r.URL.RawPath != "" || r.RequestURI != "" || !ip.Is4() || !protocol.IsTailnetIP(ip) {
		return 0
	}
	switch r.URL.RequestURI() {
	case "/localapi/v0/prefs":
		return 1
	case "/localapi/v0/status?peers=false":
		return 2
	case "/localapi/v0/whois?addr=" + url.QueryEscape(netip.AddrPortFrom(ip, fieldPort).String()):
		return 3
	case "/localapi/v0/status":
		return 4
	case "/localapi/v0/observer/full":
		if r.Header.Get("X-Observer-Network") == "" && r.Header.Get("X-Observer-Passive") == "1" && r.Header.Get(protocol.RelaysHeader) == "1" {
			return 5
		}
	}
	return 0
}

// Caller sees the same response types as the installed SDK, but there is
// never an HTTP socket, proxy, general-purpose request or profile mutation.
func (t *backgroundTransport) RoundTrip(r *http.Request) (resp *http.Response, err error) {
	if r != nil && r.Body != nil {
		return nil, errors.Join(errIdentity, r.Body.Close())
	}
	if t == nil || !t.binding.Valid() || t.open == nil || t.verify == nil {
		return nil, errIdentity
	}
	op := backgroundOp(r, t.binding.IP)
	if op == 0 || r.Context().Err() != nil {
		return nil, errIdentity
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	c, e := t.open(ctx)
	if e != nil || c == nil {
		return nil, errIdentity
	}
	closePipe := sync.OnceValue(c.Close)
	release := context.AfterFunc(ctx, func() {
		if closePipe() != nil {
			cancel()
		}
	})
	defer func() {
		release()
		if closePipe() != nil || ctx.Err() != nil {
			if resp != nil {
				err = errors.Join(err, resp.Body.Close())
				resp = nil
			}
			err = errors.Join(err, errIdentity)
		}
	}()
	deadline, ok := ctx.Deadline()
	if !ok || c.SetDeadline(deadline) != nil || !t.verify(ctx, c) {
		return nil, errIdentity
	}
	var msg [21]byte
	copy(msg[:4], backgroundWire)
	msg[4] = op
	copy(msg[5:], t.binding.Generation[:])
	if n, e := c.Write(msg[:]); e != nil || n != len(msg) {
		return nil, errIdentity
	}
	var hdr [9]byte
	if _, e := io.ReadFull(c, hdr[:]); e != nil || !bytes.Equal(hdr[:5], msg[:5]) {
		return nil, errIdentity
	}
	n := binary.BigEndian.Uint32(hdr[5:])
	if n == 0 || n > protocol.MaxUncompressedBatchBytes {
		return nil, errIdentity
	}
	data := make([]byte, n)
	if _, e := io.ReadFull(c, data); e != nil || ctx.Err() != nil {
		clear(data)
		return nil, errIdentity
	}
	return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Header: http.Header{"Content-Type": {"application/json"}}, Request: r,
		ContentLength: int64(n), Body: &backgroundPayload{Reader: bytes.NewReader(data), data: data}}, nil
}

type backgroundPayload struct {
	*bytes.Reader
	data []byte
}

func (p *backgroundPayload) Close() error { clear(p.data); return nil }
