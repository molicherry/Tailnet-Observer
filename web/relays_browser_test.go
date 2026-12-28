//go:build integration && observer_web

package web_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

// Only the Manager socket is substituted. Run the real administrative
// request, CSRF, status projection and stale-state paths in the browser.
func browserRelays(t *testing.T, ctx context.Context, meter *storage.RelayUsage) server.DERPConsole {
	t.Helper()
	var mu sync.Mutex
	var plans []d.Plan
	// Keep the synthetic billing fixture away from month boundaries. Only
	// the Manager clock is synthetic, so normal browser sessions still age.
	clock := time.Now()
	start := time.Date(2026, 5, 12, 0, 0, 0, 0, time.UTC).Unix() - 360
	view := func(ctx context.Context, draft *d.Draft) (d.Overview, error) {
		mu.Lock()
		defer mu.Unlock()
		now := start + 360 + int64(time.Since(clock)/time.Second)
		current := d.Report{Node: "relay-east", Version: d.Version, State: "running",
			Revision: d.Hash("east"), Checked: now, Since: start, Endpoint: "100.64.0.9:33433",
			Counters: &d.Counters{Clients: 2, In: 1536, Out: 1024, Sent: 2, Received: 3}}
		previous := current
		previous.Node = "relay-west"
		previous.Checked -= 60
		delayed := previous
		delayed.Node, delayed.Revision, delayed.Endpoint = "relay-late", d.Hash("delayed"), "100.64.0.11:33433"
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
		return d.Overview{Now: now, Nodes: []d.Node{{Report: current, Seen: now}, {Report: previous, Seen: now - 60}, {Report: delayed, Seen: now}}, Plans: plans}, ctx.Err()
	}
	for _, age := range []int64{40, 20, 0} {
		o, err := view(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		o.Now -= age
		for i := range o.Nodes {
			o.Nodes[i].Seen -= age
			o.Nodes[i].Checked -= age
		}
		if age > 0 {
			o.Nodes[0].Since -= 120
			c := d.Counters{}
			if age == 20 {
				c.In, c.Out, c.Received, c.Sent = 2<<30, 8<<30, 1<<21, 1<<23
			}
			o.Nodes[0].Counters = &c
		}
		if err := meter.Observe(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	return view
}
