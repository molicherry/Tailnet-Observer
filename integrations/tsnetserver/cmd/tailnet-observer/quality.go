package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
)

// The GTK application keeps exactly the last snapshot in memory. A slot is
// scoped to this daemon incarnation, account and peer generation. It never
// relies on a name, address or row order, nor discloses the underlying IDs.
type localReading struct {
	Slot string
	full.Reading
}

func snapshotWithLinks(ctx context.Context, lc *local.Client, initial snapshot, st *ipnstate.Status, prefs *ipn.Prefs) (snapshot, *ipnstate.Status, error) {
	if st == nil || st.Self == nil || st.CurrentTailnet == nil || initial.State != "Running" {
		return snapshot{}, nil, errCore
	}
	read, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	f, cached, e := full.ReadLocalOverview(read, lc.DoLocalRequest, string(st.Self.ID), "linux")
	cancel()
	after, err := lc.Status(ctx)
	if err != nil || ctx.Err() != nil || !same(st, after) {
		return snapshot{}, nil, errCore
	}
	// An older or unavailable LocalAPI still leaves verified device status.
	var quality map[string]*localReading
	if e == nil && len(f.Quality) > 0 {
		quality = make(map[string]*localReading, len(f.Quality))
		for id, r := range f.Quality {
			h := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%d\x00%s\x00%d", f.Source, st.CurrentTailnet.StableID, st.Self.ID, st.Self.UserID, id, f.Peers[id].Generation)))
			quality[id] = &localReading{Slot: hex.EncodeToString(h[:16]), Reading: r}
		}
	}
	now := time.Now()
	v, err := summarizeWithLinks(after, prefs, now, quality, f.Peers)
	if err == nil && e == nil {
		v.Environment = networkText(cached, now)
	}
	return v, after, err
}
