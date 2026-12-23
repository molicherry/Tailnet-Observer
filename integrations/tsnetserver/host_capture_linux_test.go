package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/client/local"
)

func TestHostCaptureTransport(t *testing.T) {
	for _, path := range []string{"status", "observer/full", "whois", "prefs", "status?peers=false", "status?", "logout", "status#x", "observer%2ffull"} {
		req, err := http.NewRequest("GET", "http://local-tailscaled.sock/localapi/v0/"+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		sample := path == "status" || path == "observer/full"
		if allowedHostSample(req) != sample || sample && allowedHostRead(req) {
			t.Fatal("overlapping host capabilities", path)
		}
		req.Method = http.MethodPost
		if allowedHostSample(req) {
			t.Fatal("write allowed")
		}
	}
	for _, legacy := range []bool{true, false} {
		ctx := t.Context()
		api, sys, cfg := fakeHostIdentity(legacy)
		api.self.Self.OS = "linux"
		g, err := sys.guard(cfg.Namespace, api.self.TailscaleIPs[0], cfg.Host, api.idx)
		if err != nil {
			t.Fatal(err)
		}
		liteID, ns := ingest.CollectorIdentity(cfg.Namespace, cfg.Namespace.ServerNodeID, [32]byte{1})
		fullID, fullNS := ingest.WriterIdentity(cfg.Namespace, cfg.Namespace.ServerNodeID, [32]byte{2}, true)
		var statuses, frames int
		var drift, wrongNet bool
		inner := coreTransport(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Authorization") != "" {
				t.Fatal("unexpected credential")
			}
			var value any
			switch r.URL.Path {
			case "/localapi/v0/status":
				statuses++
				status := *api.self
				if wrongNet {
					tailnet := *status.CurrentTailnet
					tailnet.StableID = "unrelated"
					status.CurrentTailnet = &tailnet
				}
				value = status
				if drift {
					api.idx++
				}
			case "/localapi/v0/observer/full":
				frames++
				value = full.Frame{Revision: ingest.FullRevision, Self: ns.ServerNodeID, Source: "mc-01010101010101010101010101010101", Peers: map[string]protocol.CorePeer{}}
			default:
				t.Fatal("unexpected host endpoint")
			}
			data, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			return &http.Response{StatusCode: 200, Header: make(http.Header), Request: r, Body: io.NopCloser(bytes.NewReader(data))}, nil
		})
		read := g.captureHost(&local.Client{OmitAuth: true, UseSocketOnly: true, Transport: hostTransport{inner, allowedHostSample}})
		if b, err := read(ctx, liteID, ns); err != nil || b.Node.AgentMode != protocol.AgentModeLite || frames != 0 || statuses != 1 {
			t.Fatal("Lite missing or overprivileged", err)
		}
		if b, err := read(ctx, fullID, fullNS); err != nil || b.Node.AgentMode != protocol.AgentModeFull || frames != 2 || statuses != 2 {
			t.Fatal("Full frame not bracketed", err)
		}
		wrongNet = true
		if b, err := read(ctx, liteID, ns); err == nil || b != nil {
			t.Fatal("unexpected network accepted")
		}
		wrongNet, drift = false, true
		if b, err := read(ctx, liteID, ns); err == nil || b != nil {
			t.Fatal("accepted after device replacement")
		}
		if b, err := read(ctx, liteID, ns); err == nil || b != nil || statuses != 4 {
			t.Fatal("read unverified host")
		}
	}
}
