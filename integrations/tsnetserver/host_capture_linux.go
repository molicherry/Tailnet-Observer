package main

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/client/local"
	"tailscale.com/ipn/ipnstate"
)

// This transport is used by the consented worker alone. Listener identity
// checks still have no access to the peer list or the Full frame.
func allowedHostSample(r *http.Request) bool {
	return localHostRead(r) && (r.URL.RequestURI() == "/localapi/v0/status" || r.URL.RequestURI() == "/localapi/v0/observer/full")
}

func (g *hostGuard) captureHost(lc *local.Client) server.HostCapture {
	var sampler lite.HostSampler
	return func(ctx context.Context, agent string, ns protocol.NamespaceBinding) (*protocol.TelemetryBatch, error) {
		pin := g.v.ns
		pin.LocalNodeID, pin.InstanceID = pin.ServerNodeID, ns.InstanceID
		if ns != pin || g.check(ctx, false) != nil {
			return nil, errHost
		}
		collect := func(ctx context.Context) (protocol.NodeSnapshot, error) {
			data, err := readLocalCore(ctx, lc, "status")
			if err != nil {
				return protocol.NodeSnapshot{}, errHost
			}
			defer clear(data)
			// Verify this response too, even if the surrounding checks pass.
			var st ipnstate.Status
			if json.Unmarshal(data, &st) != nil || !st.TUN || !st.HaveNodeKey || !g.v.validSelfFor(&st, g.allowPairedNetwork) {
				return protocol.NodeSnapshot{}, errHost
			}
			return lite.ParseStatus(data, ns.TailnetID)
		}
		var core func(context.Context) (full.Frame, error)
		if ingest.FullCollector(agent) {
			core = func(ctx context.Context) (full.Frame, error) { return readFullCore(ctx, lc, pin.ServerNodeID) }
		}
		b, err := sampler.Capture(ctx, agent, ns, collect, core)
		if err != nil || g.check(ctx, false) != nil {
			return nil, errHost
		}
		return b, nil
	}
}
