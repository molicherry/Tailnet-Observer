//go:build windows && observer_windows_full

package main

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/test/testutil"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/types/key"
)

func TestReceiverDiscoveryProfileBarrier(t *testing.T) {
	ctx := t.Context()
	store := desktopProfiles(filepath.Join(testutil.TempDir(t), "private"))
	if ok, err := store.hasDestination(ctx); err != nil || ok {
		t.Fatal("new profile")
	}
	for _, path := range []string{store.base, store.legacy} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("probe created profile")
		}
	}
	if err := checkLiteDir(store.base, true); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.hasDestination(ctx); err != nil || ok {
		t.Fatal("empty desktop root")
	}
	if err := checkLiteDir(store.legacy, true); err != nil {
		t.Fatal(err)
	}
	check := func(s desktopStore) {
		t.Helper()
		// No LocalAPI client is supplied. An existing profile, including a
		// pending CLI request, must short circuit all discovery.
		r, err := discoverDesktop(ctx, s, nil, windowsfull.Installation{}, windowsfull.MonitorHello{})
		if err != nil || !r.Existing || len(r.Verified) != 0 {
			t.Fatal("old selection not preserved")
		}
	}
	if ok, err := store.hasDestination(ctx); err != nil || ok {
		t.Fatal("empty CLI directory prevented first use")
	}
	lock, err := lockLite(store.legacy)
	if err != nil || lock.Close() != nil {
		t.Fatal("CLI lock fixture")
	}
	if ok, err := store.hasDestination(ctx); err != nil || ok {
		t.Fatal("stale lock treated as configuration")
	}
	_, _, saved, _ := startupFixture(t, false)
	if err := saveWriter(ctx, store.legacy, saved); err != nil {
		t.Fatal("CLI profile fixture")
	}
	check(store)
	for _, approved := range []bool{false, true} {
		s, _, _, _ := startupFixture(t, approved)
		check(s)
	}
	broken := desktopProfiles(filepath.Join(testutil.TempDir(t), "malformed"))
	if checkLiteDir(broken.base, true) != nil || os.WriteFile(filepath.Join(broken.base, "current.sel"), []byte("broken"), 0600) != nil {
		t.Fatal("fixture")
	}
	if _, err := broken.hasDestination(ctx); !errors.Is(err, errDesktopStore) {
		t.Fatal("unreadable selection treated as empty")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := store.hasDestination(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatal("cancel ignored")
	}
}

func TestReceiverPendingAfterEmptyCLI(t *testing.T) {
	ctx := t.Context()
	store := desktopProfiles(filepath.Join(testutil.TempDir(t), "first"))
	if checkLiteDir(store.base, true) != nil || checkLiteDir(store.legacy, true) != nil {
		t.Fatal("empty directories")
	}
	_, _, writer, _ := startupFixture(t, false)
	choice, err := store.choice(ctx, credentialKey(writer), false)
	if err != nil || choice.root == store.legacy || checkLiteDir(choice.root, true) != nil || saveWriter(ctx, choice.root, writer) != nil {
		t.Fatal("unexpected writer directory")
	}
	if err := store.stageApplication(ctx, choice); err != nil {
		t.Fatal("failed to remember first pending request")
	}
	current, err := store.current(ctx)
	if err != nil || current != choice {
		t.Fatal("lost pending selection")
	}
	result, err := discoverDesktop(ctx, store, nil, windowsfull.Installation{}, windowsfull.MonitorHello{})
	if err != nil || !result.Existing || len(result.Verified) != 0 {
		t.Fatal("a restart tried to discover a replacement")
	}
}

func TestReceiverDiscoveryOnlineOnly(t *testing.T) {
	client, _ := fixture()
	st := client.self
	st.TUN = true
	now := time.Now()
	past := now.Add(-time.Second)
	p := &ipnstate.PeerStatus{ID: "receiver", Online: true, HostName: "observer-server", TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.3")}}
	st.Peer = map[key.NodePublic]*ipnstate.PeerStatus{key.NewNode().Public(): p}
	if got := desktopReceiverPeers(st, now); len(got) != 1 || !got[0].Hint {
		t.Fatal("eligible receiver")
	}
	for _, mutate := range []func(*ipnstate.Status, *ipnstate.PeerStatus){
		func(s *ipnstate.Status, p *ipnstate.PeerStatus) { s.TUN = false },
		func(s *ipnstate.Status, p *ipnstate.PeerStatus) { s.BackendState = "Stopped" },
		func(s *ipnstate.Status, p *ipnstate.PeerStatus) { s.CurrentTailnet = nil },
		func(s *ipnstate.Status, p *ipnstate.PeerStatus) { p.ShareeNode = true },
		func(s *ipnstate.Status, p *ipnstate.PeerStatus) { p.AltSharerUserID = 1 },
		func(s *ipnstate.Status, p *ipnstate.PeerStatus) { p.Online = false },
		func(s *ipnstate.Status, p *ipnstate.PeerStatus) { p.Expired = true },
		func(s *ipnstate.Status, p *ipnstate.PeerStatus) { p.KeyExpiry = &past },
	} {
		s, peer := *st, *p
		s.Peer = map[key.NodePublic]*ipnstate.PeerStatus{key.NewNode().Public(): &peer}
		mutate(&s, &peer)
		if len(desktopReceiverPeers(&s, now)) != 0 {
			t.Fatal("ineligible peer")
		}
	}
}

func TestReceiverSelectionMustStillMatchWhoIs(t *testing.T) {
	_, d, client := pinnedFixture(t)
	src := liveNode{id: "srv", tailnet: "tn", ip: client.self.TailscaleIPs[0]}
	ip := d.target.Addr()
	req := windowsfull.MonitorTarget{IP: ip, Receiver: windowsfull.ReceiverPin(src.tailnet, src.id, "reader", ip)}
	target, err := desktopDestination(t.Context(), client, src, req)
	if err != nil || target.ns.ServerNodeID != "reader" || !target.full || target.ip != ip {
		t.Fatal("valid peer lost")
	}
	client.peer.Node.StableID = "replacement"
	if _, err := desktopDestination(t.Context(), client, src, req); !errors.Is(err, errIdentity) {
		t.Fatal("address reassignment")
	}
	if err := verifyDesktopReceiver(t.Context(), nil, src, windowsfull.ReceiverOption{IP: ip, Pin: req.Receiver}); !errors.Is(err, errIdentity) {
		t.Fatal("automatic proof for a device without a hint")
	}
}

func TestReceiverDiscoveryBoundedParallelAndOrdered(t *testing.T) {
	opts := []windowsfull.ReceiverOption{{Pin: [32]byte{99}}}
	for n := byte(1); n <= 8; n++ {
		opts = append(opts, windowsfull.ReceiverOption{Hint: true, Pin: [32]byte{n}})
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var count atomic.Int32
	ready := make(chan struct{})
	got := findDesktopReceivers(ctx, opts, func(probe context.Context, o windowsfull.ReceiverOption) error {
		deadline, ok := probe.Deadline()
		if !ok || time.Until(deadline) > 2500*time.Millisecond || o.Pin[0] < 1 || int(o.Pin[0]) > windowsfull.ReceiverLimit {
			t.Error("unexpected candidate or missing deadline")
		}
		if count.Add(1) == windowsfull.ReceiverLimit {
			close(ready)
		}
		select {
		case <-ready:
		case <-probe.Done():
			return probe.Err()
		}
		if o.Pin[0] == 2 {
			return errIdentity
		}
		if o.Pin[0] == 3 {
			return context.DeadlineExceeded
		}
		return nil
	})
	if count.Load() != 4 || got.Existing || !slices.Equal(got.Verified, [][32]byte{{1}, {4}}) {
		t.Fatal("wrong scope or unstable results")
	}
	cancel()
	got = findDesktopReceivers(ctx, opts, func(context.Context, windowsfull.ReceiverOption) error { t.Fatal("started after cancel"); return nil })
	if got.Existing || len(got.Verified) != 0 {
		t.Fatal("cancelled")
	}
}

func TestReceiverDiscoveryReturnsBeforeParentCloses(t *testing.T) {
	for _, mode := range []string{"empty", "existing", "verified", "corrupt", "denied"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			input, parent, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := parent.Close(); err != nil {
					t.Error(err)
				}
			}()
			hello := windowsfull.MonitorHello{'T', 'O', 'F', '1', 7}
			frame, err := windowsfull.VersionedMonitorRequest(hello, windowsfull.MonitorTarget{Discover: true})
			if err != nil {
				t.Fatal(err)
			}
			var result windowsfull.ReceiverResult
			switch mode {
			case "existing":
				result.Existing = true
			case "verified":
				result.Verified = [][32]byte{{1}, {2}}
			case "corrupt":
				result.Verified = [][32]byte{{}}
			}
			lookup := func(_ context.Context, got windowsfull.MonitorHello) (windowsfull.ReceiverResult, error) {
				if got != hello {
					t.Error("hello changed")
				}
				if mode == "denied" {
					return result, errIdentity
				}
				return result, nil
			}
			var output bytes.Buffer
			done := make(chan error, 1)
			go func() {
				done <- monitorSession(ctx, input, &output, lookup, func(context.Context, windowsfull.MonitorHello, windowsfull.MonitorTarget, func(string), chan<- lite.EchoSample) error {
					t.Error("discovery entered writer")
					return errProfile
				})
			}()
			if n, err := parent.Write(frame); n != len(frame) || err != nil {
				t.Fatal("request write")
			}
			select {
			case <-ctx.Done():
				t.Fatal("waited on parent")
			case err := <-done:
				if mode == "denied" || mode == "corrupt" {
					if err == nil || output.Len() != 0 {
						t.Fatal("leaked invalid discovery")
					}
					return
				}
				expected, encodeErr := result.Frame()
				if err != nil || encodeErr != nil || !bytes.Equal(output.Bytes(), expected) {
					t.Fatal("response not isolated", err)
				}
			}
		})
	}
}
