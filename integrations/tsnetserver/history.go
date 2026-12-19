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

type historyFilter struct {
	start, end time.Time
	week       bool
}

func parseHistoryFilter(args []string) ([]string, historyFilter, error) {
	n := len(args)
	if n >= 3 && args[n-1] == "--week" {
		return args[:n-1], historyFilter{week: true}, nil
	}
	if n >= 5 && args[n-3] == "--range" {
		a, err1 := time.Parse(time.RFC3339, args[n-2])
		b, err2 := time.Parse(time.RFC3339, args[n-1])
		if err1 != nil || err2 != nil || a.Unix() <= 0 || !a.Before(b) || !a.Equal(a.Truncate(time.Hour)) || !b.Equal(b.Truncate(time.Hour)) || b.Sub(a) > history.Retention {
			return nil, historyFilter{}, errProfile
		}
		return args[:n-3], historyFilter{start: a, end: b}, nil
	}
	return args, historyFilter{}, nil
}

func (f historyFilter) parameters() (string, time.Duration) {
	if f.week {
		return "/7d", history.Week
	}
	if !f.start.IsZero() {
		return fmt.Sprintf("/range/%d/%d", f.start.Unix(), f.end.Unix()), f.end.Sub(f.start)
	}
	return "", history.Window
}

// Read with the pinned reader route, never the upload credential. Print only
// aggregate counts and timestamps so a check need not expose node identities.
func showLiteHistory(ctx context.Context, policy sdk.DialPolicyConfig, c liteCredential, peer string) error {
	return selectedHistory(ctx, policy, c, primarySelection(c), peer)
}

func selectedHistory(ctx context.Context, policy sdk.DialPolicyConfig, c liteCredential, sel readSelection, peer string) error {
	return historyFor(ctx, policy, c, sel, peer, historyFilter{})
}

func historyFor(ctx context.Context, policy sdk.DialPolicyConfig, c liteCredential, sel readSelection, peer string, filter historyFilter) error {
	if peer == "" {
		peer = sel.ns.ServerNodeID
	}
	if !ingest.ValidID(peer) || peer == sel.ns.LocalNodeID || c.Role != "reader" {
		return errProfile
	}
	var r server.LinkHistory
	suffix, width := filter.parameters()
	if !readPinnedJSON(ctx, policy, c.Token, sel.prefix+"links/"+peer+"/history"+suffix, 200, &r) || !validHistoryRange(r, sel.ns, peer, filter) {
		return errors.New("cannot confirm the paired link history. Check the server version, current peer visibility and reader permissions")
	}
	kind := "peer"
	if r.ObserverServer {
		kind = "monitor"
	}
	_, err := fmt.Printf("%dh, outbound %s link, through %s. Samples %d, covered %s, known active %s, changes %d, excluded %d, limited %t.\n",
		width/time.Hour, kind, r.End.UTC().Format(time.RFC3339), r.Samples, width-time.Duration(r.Totals[history.Gap])*time.Millisecond,
		time.Duration(r.Totals.KnownMS())*time.Millisecond, r.ChangeCount, r.Excluded, r.Limited)
	return err
}

func expectedHistory(r server.LinkHistory, ns protocol.NamespaceBinding, peer string) bool {
	return validHistoryRange(r, ns, peer, historyFilter{})
}

func validHistoryRange(r server.LinkHistory, ns protocol.NamespaceBinding, peer string, f historyFilter) bool {
	_, width := f.parameters()
	limit := history.MaxSamples
	if width > history.Window {
		limit = history.MaxWeekSamples
	}
	if !f.start.IsZero() && (!r.Start.Equal(f.start) || !r.End.Equal(f.end)) {
		return false
	}
	if r.Aggregated {
		if f.start.IsZero() {
			return false
		}
		limit = int(width/time.Hour) * 512
	}
	if r.Source != ns.LocalNodeID || r.Target != peer || r.ObserverServer != (peer == ns.ServerNodeID) || r.Start.IsZero() ||
		r.End.Sub(r.Start) != width || len(r.Hours) != int(width/time.Hour) || (len(r.Minutes) != 60 && !(r.Aggregated && len(r.Minutes) == 0)) || r.Samples < 0 || r.Excluded < 0 ||
		r.Samples > limit || r.Excluded > limit-r.Samples || len(r.Changes) != min(history.MaxChanges, r.ChangeCount) {
		return false
	}
	var total int64
	for k, ms := range r.Totals {
		switch k {
		case history.Direct4, history.Direct6, history.PeerRelay, history.DERP, history.Mixed, history.ActiveUnknown, history.Idle, history.Unknown, history.Gap:
		default:
			return false
		}
		if ms < 0 || ms > width.Milliseconds() {
			return false
		}
		total += ms
	}
	return total == width.Milliseconds()
}
