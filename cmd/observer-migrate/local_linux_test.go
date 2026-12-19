//go:build linux && amd64

package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

type fixedResponse func(*http.Request) (*http.Response, error)

func (f fixedResponse) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLinuxReadOnlyDaemonAPI(t *testing.T) {
	for _, scenario := range []string{"ok", "redirect", "oversized", "error", "bad-json", "wrong-path", "cancel"} {
		t.Run(scenario, func(t *testing.T) {
			calls := 0
			path := "status?peers=false"
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch scenario {
			case "wrong-path":
				path = "not-allowed"
			case "cancel":
				cancel()
			}
			rt := fixedResponse(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.Method != http.MethodGet || req.Host != "local-tailscaled.sock" || req.URL.RequestURI() != "/localapi/v0/status?peers=false" || req.Body != nil {
					t.Fatal("unexpected request")
				}
				body := testStatus
				status := 200
				switch scenario {
				case "redirect":
					status = 307
				case "oversized":
					body += strings.Repeat(" ", protocol.MaxUncompressedBatchBytes)
				case "error":
					return nil, errors.New("synthetic private response")
				case "bad-json":
					body = "synthetic private response"
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			var st localStatus
			err := readLocal(ctx, rt, path, &st)
			if scenario == "ok" {
				if err != nil || st.Self == nil || !st.TUN {
					t.Fatal("status", err)
				}
			} else if err != errLocal {
				t.Fatal("unfiltered or unhandled API error")
			}
			if calls > 1 || scenario == "wrong-path" && calls != 0 {
				t.Fatal("request escaped allowlist")
			}
		})
	}
}

func TestCommandOutputBound(t *testing.T) {
	var dst limitedOutput
	src := strings.NewReader(strings.Repeat("x", 65537))
	if _, err := io.Copy(&dst, src); !errors.Is(err, errManager) || dst.buf.Len() > 65536 {
		t.Fatal("oversized systemctl reply")
	}
}
