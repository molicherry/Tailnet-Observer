//go:build windows && observer_windows_full

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	wc "github.com/molicherry/Tailnet-Observer/internal/wincollector"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/client/local"
)

func testFeedBinding() wc.Binding {
	ip := netip.MustParseAddr("100.64.0.1")
	return wc.Binding{IP: ip, Pin: windowsfull.ReceiverPin("network", "source", "receiver", ip), Generation: [16]byte{1}}
}

func TestBackgroundFeedReadOnly(t *testing.T) {
	b := testFeedBinding()
	const prefix = "http://local-tailscaled.sock/localapi/v0/"
	for _, row := range []struct {
		method, target string
		full           bool
		want           byte
	}{
		{"GET", "prefs", false, 1}, {"GET", "status?peers=false", false, 2},
		{"GET", "whois?addr=100.64.0.1%3A8080", false, 3}, {"GET", "status", false, 4},
		{"GET", "observer/full", true, 5},
		{"POST", "prefs", false, 0}, {"GET", "status?", false, 0}, {"GET", "status?peers=true", false, 0},
		{"GET", "whois?addr=100.64.0.2%3A8080", false, 0}, {"GET", "whois?addr=100.64.0.1%3A80", false, 0},
		{"GET", "whois?addr=100.64.0.1%3A8080&other=1", false, 0}, {"GET", "%73tatus", false, 0},
		{"GET", "observer/full", false, 0}, {"GET", "observer/full?debug=1", true, 0},
		{"GET", "debug", false, 0}, {"GET", "profiles", false, 0}, {"GET", "logout", false, 0},
	} {
		req, err := http.NewRequestWithContext(t.Context(), row.method, prefix+row.target, nil)
		if err != nil {
			t.Fatal(err)
		}
		if row.full {
			req.Header.Set(full.PassiveHeader, "1")
			req.Header.Set(protocol.RelaysHeader, "1")
		}
		if op := backgroundOp(req, b.IP); op != row.want {
			t.Fatalf("op %q = %d", row.target, op)
		}
		req.Host = "different.invalid"
		if backgroundOp(req, b.IP) != 0 {
			t.Fatal("foreign host")
		}
	}
	client := backgroundLocalReader(windowsfull.CollectorFeed{}, b)
	if !client.OmitAuth || !client.UseSocketOnly {
		t.Fatal("not private")
	}
	if _, ok := client.Transport.(*backgroundTransport); !ok {
		t.Fatal("not a dedicated read channel")
	}
}

func TestBackgroundFeedRejectsInvalidFrameAndLostOwner(t *testing.T) {
	for _, mode := range []string{"foreign", "truncated", "zero", "oversize", "version", "op", "cancel"} {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		var ok atomic.Bool
		tr := &backgroundTransport{binding: testFeedBinding(),
			verify: func(context.Context, net.Conn) bool { return mode != "foreign" },
			open: func(c context.Context) (net.Conn, error) {
				a, b := net.Pipe()
				go func() {
					defer func() {
						if err := a.Close(); err != nil {
							cancel()
						}
					}()
					var req [21]byte
					if _, err := io.ReadFull(a, req[:]); err != nil {
						return
					}
					if string(req[:4]) != backgroundWire || req[4] != 2 || req[5] != 1 {
						return
					}
					ok.Store(true)
					var hdr [9]byte
					copy(hdr[:5], req[:5])
					binary.BigEndian.PutUint32(hdr[5:], 2)
					switch mode {
					case "cancel":
						cancel()
						return
					case "oversize":
						binary.BigEndian.PutUint32(hdr[5:], protocol.MaxUncompressedBatchBytes+1)
					case "zero":
						binary.BigEndian.PutUint32(hdr[5:], 0)
					case "version":
						hdr[0]++
					case "op":
						hdr[4]++
					}
					if _, err := a.Write(hdr[:]); err != nil {
						return
					}
					if mode != "truncated" {
						if _, err := a.Write([]byte("{}")); err != nil {
							return
						}
					}
				}()
				return b, nil
			},
		}
		lc := &local.Client{Transport: tr, OmitAuth: true, UseSocketOnly: true}
		if result, err := lc.StatusWithoutPeers(ctx); err == nil || result != nil || ok.Load() != (mode != "foreign") {
			t.Errorf("%s accepted", mode)
		}
		cancel()
	}
}
func TestBackgroundRequiresCompatibleUnattendedCore(t *testing.T) {
	for _, tc := range []struct {
		version string
		force   bool
		want    error
	}{
		{"", true, errBackgroundUpgrade}, {"2", true, errBackgroundUpgrade}, {"1", false, errBackgroundUnattended}, {"1", true, nil},
	} {
		calls := 0
		client := &local.Client{OmitAuth: true, Transport: coreTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.Method != "GET" {
				t.Fatal("unexpected write")
			}
			res := &http.Response{Request: r, StatusCode: 200, Header: http.Header{}}
			body := "{}"
			switch r.URL.RequestURI() {
			case "/localapi/v0/observer/full":
				if tc.version != "" {
					res.Header.Set("X-Observer-Background", tc.version)
				}
			case "/localapi/v0/prefs":
				body = `{"WantRunning":true}`
				if tc.force {
					body = `{"WantRunning":true,"ForceDaemon":true}`
				}
			default:
				t.Fatal("unexpected check")
			}
			res.Body = io.NopCloser(strings.NewReader(body))
			return res, nil
		})}
		if e := checkBackgroundCapability(t.Context(), client); !errors.Is(e, tc.want) || (calls == 1) != (tc.version != "1") {
			t.Fatal("invalid capability gate", e, calls)
		}
	}
}
