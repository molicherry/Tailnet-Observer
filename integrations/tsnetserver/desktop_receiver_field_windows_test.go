//go:build windows && integration && observer_receiver_field && ts_omit_logtail && observer_windows_full

package main

import (
	"context"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"tailscale.com/client/local"
)

// Opt in only for a known, independently pinned Full receiver. No local
// profile, free-form address, enrollment request or server mutation.
func TestDesktopReceiverField(t *testing.T) {
	want, err := hex.DecodeString(os.Getenv("OBSERVER_RECEIVER_FIELD_PIN"))
	if err != nil || len(want) != 32 || [32]byte(want) == [32]byte{} || checkEnvironment() != nil {
		t.Fatal("missing confirmed receiver or unsafe environment")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	lc := &local.Client{UseSocketOnly: true, OmitAuth: true}
	src, err := installedNode(ctx, lc, false)
	if err != nil {
		t.Fatal("local identity or interface unavailable")
	}
	st, err := lc.Status(ctx)
	current, identityErr := liveIdentity(st, false)
	if err != nil || identityErr != nil || src != current {
		t.Fatal("local identity changed")
	}
	options := desktopReceiverPeers(st, time.Now())
	var target windowsfull.ReceiverOption
	for i, o := range options {
		if i < windowsfull.ReceiverLimit && o.Hint && o.Pin == [32]byte(want) {
			target = o
			break
		}
	}
	if !target.Hint {
		t.Fatal("known receiver not among eligible automatic candidates")
	}
	start := time.Now()
	found := findDesktopReceivers(ctx, []windowsfull.ReceiverOption{target}, func(probe context.Context, o windowsfull.ReceiverOption) error {
		return verifyDesktopReceiver(probe, lc, src, o)
	})
	if ctx.Err() != nil || len(found.Verified) != 1 || found.Verified[0] != target.Pin {
		t.Fatal("anonymous Full challenge not confirmed within the discovery budget")
	}
	t.Logf("one confirmed candidate, anonymous Full proof returned in %v", time.Since(start).Round(time.Millisecond))
}
