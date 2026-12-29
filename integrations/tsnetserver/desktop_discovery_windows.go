//go:build windows && observer_windows_full

package main

import (
	"context"
	"errors"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/enroll"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"tailscale.com/client/local"
	"tailscale.com/ipn/ipnstate"
)

// A startup preference may be absent even when the writer is still pending,
// belongs to another profile, or comes from the CLI. Never discover a
// replacement based on a missing preference or a failed connection.
func (s desktopStore) hasDestination(ctx context.Context) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if _, err := os.Lstat(s.base); err == nil {
		if checkLiteDir(s.base, false) != nil {
			return false, errDesktopStore
		}
		key, err := s.selector(ctx, "current")
		if err != nil {
			return false, errDesktopStore
		}
		if key != "" {
			return true, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, errDesktopStore
	}
	exists, err := s.legacyWriter(ctx)
	if err != nil {
		return false, errDesktopStore
	}
	return exists, ctx.Err()
}

func desktopReceiverPeers(st *ipnstate.Status, now time.Time) []windowsfull.ReceiverOption {
	if st == nil || !st.TUN || st.Self == nil || st.CurrentTailnet == nil || st.BackendState != "Running" {
		return nil
	}
	peers := make([]windowsfull.ReceiverPeer, 0, len(st.Peer))
	for _, p := range st.Peer {
		if p == nil {
			continue
		}
		entry := windowsfull.ReceiverPeer{ID: string(p.ID), DNSName: p.DNSName, HostName: p.HostName, IPs: p.TailscaleIPs,
			Eligible: p.Online && !p.Expired && (p.KeyExpiry == nil || p.KeyExpiry.IsZero() || p.KeyExpiry.After(now)) && !p.ShareeNode && p.AltSharerUserID == 0}
		if p.Tags != nil {
			entry.Tags = p.Tags.AsSlice()
		}
		peers = append(peers, entry)
	}
	return windowsfull.ReceiverOptions(string(st.CurrentTailnet.StableID), string(st.Self.ID), peers)
}

// No writer, token, registration or data directory is needed to prove a
// candidate. WithProof issues only POST /api/v1/collectors/full/verify with
// a fresh nonce through the normal verified and interface-pinned transport.
func verifyDesktopReceiver(ctx context.Context, lc *local.Client, src liveNode, option windowsfull.ReceiverOption) error {
	if !option.Hint || option.Pin == [32]byte{} {
		return errIdentity
	}
	target, err := desktopDestination(ctx, lc, src, windowsfull.MonitorTarget{IP: option.IP, Receiver: option.Pin})
	if err != nil {
		return err
	}
	ns := target.ns
	ns.LocalNodeID, ns.InstanceID = src.id, "full-discovery-v1"
	base, err := livePolicy(lc, ns, src.ip, target.ip)
	if err != nil {
		return err
	}
	verified := enroll.WithProof(base, ns, target.ip, true)
	return verified.VerifyTailnetPeer(ctx, target.ip, ns.ServerNodeID)
}

// Limit work independently of the peer count. A non-response is not
// evidence of an Observer service. Preserve deterministic display order.
func findDesktopReceivers(ctx context.Context, options []windowsfull.ReceiverOption, verify func(context.Context, windowsfull.ReceiverOption) error) windowsfull.ReceiverResult {
	var found windowsfull.ReceiverResult
	var results [windowsfull.ReceiverLimit][32]byte
	var group sync.WaitGroup
	n := 0
	for _, option := range options {
		if n == len(results) || ctx.Err() != nil {
			break
		}
		if !option.Hint {
			continue
		}
		idx := n
		n++
		group.Go(func() {
			probe, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
			defer cancel()
			if verify(probe, option) == nil && probe.Err() == nil {
				results[idx] = option.Pin
			}
		})
	}
	group.Wait()
	for _, pin := range results {
		if pin != [32]byte{} && !slices.Contains(found.Verified, pin) {
			found.Verified = append(found.Verified, pin)
		}
	}
	return found
}

func discoverDesktop(ctx context.Context, store desktopStore, lc *local.Client, instance windowsfull.Installation, hello windowsfull.MonitorHello) (windowsfull.ReceiverResult, error) {
	var empty windowsfull.ReceiverResult
	check, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	exists, err := store.hasDestination(check)
	if err != nil || exists {
		return windowsfull.ReceiverResult{Existing: exists}, err
	}
	src, err := installedNode(check, lc, false)
	binding, ok := instance.MonitorBinding(src.id)
	if err != nil || !ok || hello != binding {
		return empty, errIdentity
	}
	st, err := lc.Status(check)
	current, identityErr := liveIdentity(st, false)
	if err != nil || identityErr != nil || src != current {
		return empty, errIdentity
	}
	found := findDesktopReceivers(check, desktopReceiverPeers(st, time.Now()), func(c context.Context, o windowsfull.ReceiverOption) error {
		return verifyDesktopReceiver(c, lc, src, o)
	})
	if check.Err() != nil {
		return empty, check.Err()
	}
	return found, nil
}
