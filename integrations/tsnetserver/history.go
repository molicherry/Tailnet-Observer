package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

// Read with the pinned reader route, never the upload credential. Print only
// aggregate counts and timestamps so a check need not expose node identities.
func showLiteHistory(ctx context.Context, policy sdk.DialPolicyConfig, c liteCredential, peer string) error {
	return selectedHistory(ctx, policy, c, primarySelection(c), peer)
}

func selectedHistory(ctx context.Context, policy sdk.DialPolicyConfig, c liteCredential, sel readSelection, peer string) error {
	if peer == "" {
		peer = sel.ns.ServerNodeID
	}
	if !ingest.ValidID(peer) || peer == sel.ns.LocalNodeID || c.Role != "reader" {
		return errProfile
	}
	var r server.LinkHistory
	if !readPinnedJSON(ctx, policy, c.Token, sel.prefix+"links/"+peer+"/history", 200, &r) || !expectedHistory(r, sel.ns, peer) {
		return errors.New("cannot confirm the paired link history. Check the server version, current peer visibility and reader permissions")
	}
	kind := "peer"
	if r.ObserverServer {
		kind = "monitor"
	}
	fmt.Printf("Last 24h, outbound %s link, through %s. Samples %d, covered %s, known active %s, changes %d, excluded %d, limited %t.\n",
		kind, r.End.UTC().Format(time.RFC3339), r.Samples, history.Window-time.Duration(r.Totals[history.Gap])*time.Millisecond,
		time.Duration(r.Totals.KnownMS())*time.Millisecond, r.ChangeCount, r.Excluded, r.Limited)
	return nil
}

func expectedHistory(r server.LinkHistory, ns protocol.NamespaceBinding, peer string) bool {
	if r.Source != ns.LocalNodeID || r.Target != peer || r.ObserverServer != (peer == ns.ServerNodeID) || r.Start.IsZero() ||
		r.End.Sub(r.Start) != history.Window || len(r.Hours) != 24 || len(r.Minutes) != 60 || r.Samples < 0 || r.Excluded < 0 ||
		r.Samples > history.MaxSamples || r.Excluded > history.MaxSamples-r.Samples || len(r.Changes) > r.ChangeCount {
		return false
	}
	var total int64
	for k, ms := range r.Totals {
		switch k {
		case history.Direct4, history.Direct6, history.PeerRelay, history.DERP, history.Mixed, history.ActiveUnknown, history.Idle, history.Unknown, history.Gap:
		default:
			return false
		}
		if ms < 0 || ms > history.Window.Milliseconds() {
			return false
		}
		total += ms
	}
	return total == history.Window.Milliseconds()
}
