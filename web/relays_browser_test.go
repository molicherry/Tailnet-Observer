//go:build integration && observer_web

package web_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/server"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

// Only the Manager socket is substituted. Run the real administrative
// request, CSRF, status projection and stale-state paths in the browser.
func browserRelays() server.DERPConsole {
	var mu sync.Mutex
	var plans []d.Plan
	start := time.Now().Unix() - 360
	return func(ctx context.Context, draft *d.Draft) (d.Overview, error) {
		mu.Lock()
		defer mu.Unlock()
		now := time.Now().Unix()
		current := d.Report{Node: "relay-east", Version: d.Version, State: "running",
			Revision: d.Hash("east"), Since: start, Endpoint: "100.64.0.9:33433",
			Counters: &d.Counters{Clients: 2, In: 1536, Out: 1024, Sent: 2, Received: 3}}
		previous := current
		previous.Node = "relay-west"
		previous.Revision = d.Hash("west")
		previous.Endpoint = "100.64.0.10:33433"
		if draft != nil {
			if len(plans) > 0 || draft.Node != current.Node || draft.Revision != current.Revision || draft.Action != "healthcheck" {
				return d.Overview{}, errors.New("unexpected draft")
			}
			b := d.Binding{Draft: *draft, Version: d.Version, Issued: now,
				Expires: now + int64(d.ApprovalWindow/time.Second), ID: strings.Repeat("a", 32)}
			plans = []d.Plan{{Binding: b, Digest: d.Hash(b), Phase: "awaiting_approval"}}
		}
		return d.Overview{Now: now, Nodes: []d.Node{{Report: current, Seen: now}, {Report: previous, Seen: now - 60}}, Plans: plans}, ctx.Err()
	}
}
