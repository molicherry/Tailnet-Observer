//go:build integration && observer_derp_lab

// Run only inside the empty, offline Linux test container in roles.sh.
package phase4

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/derpipc"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

func TestServerCanOnlyPropose(t *testing.T) {
	if os.Geteuid() != 10002 || os.Getenv("OBSERVER_OFFLINE_LAB") != "1" {
		t.Fatal("requires the dedicated offline test context")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	var target d.Report
	for {
		state, err := server.LocalDERP(ctx, nil)
		if err == nil && len(state.Nodes) == 1 && state.Nodes[0].State == "unverified" {
			target = state.Nodes[0].Report
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("runner did not report the unverified host over the private sockets")
		case <-time.After(250 * time.Millisecond):
		}
	}
	if target.Node != "primary" || target.Counters != nil || target.Endpoint != "" {
		t.Fatal("relay without a verified Tailnet identity published an endpoint or counters")
	}
	for _, path := range []string{derpipc.AdminSocket, derpipc.RelaySocket} {
		var response json.RawMessage
		if err := derpipc.Call(ctx, path, struct{}{}, &response); err == nil {
			t.Fatal("receiver UID read an independent control socket")
		}
	}
	draft := d.Draft{Node: target.Node, Action: "start", Revision: target.Revision}
	if _, err := server.LocalDERP(ctx, &draft); err == nil {
		t.Fatal("unauthenticated relay accepted a start proposal")
	}
	draft.Action = "preflight"
	view, err := server.LocalDERP(ctx, &draft)
	if err != nil || len(view.Plans) != 1 || view.Plans[0].Phase != "awaiting_approval" || view.Plans[0].Draft != draft {
		t.Fatal("unable to submit isolated preflight", err)
	}
	p := view.Plans[0]
	cmd := struct {
		Decision d.Decision `json:"decision"`
	}{d.Decision{Action: "approve", ID: p.ID, Digest: p.Digest}}
	for _, path := range []string{derpipc.ServerSocket, derpipc.AdminSocket} {
		var response json.RawMessage
		if err := derpipc.Call(ctx, path, cmd, &response); err == nil {
			t.Fatal("receiver UID could authorize its own proposal")
		}
	}
	view, err = server.LocalDERP(ctx, nil)
	if err != nil || len(view.Plans) != 1 || view.Plans[0] != p {
		t.Fatal("refused operations changed the pending proposal", err)
	}
}
