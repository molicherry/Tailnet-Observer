//go:build windows && observer_windows_full && observer_background_lab && integration

package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/lite"
	wc "github.com/molicherry/Tailnet-Observer/internal/wincollector"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/tailscale/go-winio"
	"golang.org/x/sys/windows"
	"tailscale.com/client/local"
)

// Built by TestWindowsBackgroundFeedLab with the exact Full module pin.
// Only the test pipe location and the two SCM checks are replaced.
func TestBackgroundFeedConsumerLab(t *testing.T) {
	var id [16]byte
	var expected uint32
	if _, err := io.ReadFull(os.Stdin, id[:]); err != nil || id == [16]byte{} {
		t.Fatal("lab id")
	}
	if _, err := fmt.Fscanln(os.Stdin, &expected); err != nil || expected == 0 {
		t.Fatal("lab pid")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	ip := netip.MustParseAddr("100.64.0.1")
	b := wc.Binding{IP: ip, Generation: [16]byte{1}, Pin: windowsfull.ReceiverPin("network", "source", "receiver", ip)}
	if !b.Valid() {
		t.Fatal("binding")
	}
	path := fmt.Sprintf(`\\.\pipe\Observer-Feed-Lab-%x`, id)
	trans := &backgroundTransport{binding: b, open: func(c context.Context) (net.Conn, error) {
		for {
			v, err := winio.DialPipeAccessImpLevel(c, path, windows.GENERIC_READ|windows.FILE_WRITE_DATA, winio.PipeImpLevelIdentification)
			if err == nil {
				return v, nil
			}
			select {
			case <-c.Done():
				return nil, c.Err()
			case <-time.After(time.Millisecond * 30):
			}
		}
	}, verify: func(ctx context.Context, c net.Conn) bool {
		fd, ok := c.(interface{ Fd() uintptr })
		var pid uint32
		return ok && windows.GetNamedPipeServerProcessId(windows.Handle(fd.Fd()), &pid) == nil && pid == expected && ctx.Err() == nil
	}}
	lc := &local.Client{Transport: trans, OmitAuth: true, UseSocketOnly: true}
	p, err := lc.GetPrefs(ctx)
	if err != nil || p == nil || !p.ForceDaemon || !p.WantRunning || p.Hostname != "" || p.LoggedOut {
		t.Fatal("prefs")
	}
	st, err := lc.StatusWithoutPeers(ctx)
	if err != nil || st == nil || len(st.Peer) != 0 || st.AuthURL != "" || st.CurrentTailnet == nil || st.CurrentTailnet.MagicDNSSuffix != "" {
		t.Fatal("self")
	}
	live, err := liveIdentity(st, false)
	if err != nil || live.id != "source" || live.tailnet != "network" || live.ip.String() != "100.64.0.2" {
		t.Fatal("identity")
	}
	w, err := lc.WhoIs(ctx, "100.64.0.1:8080")
	if err != nil || w == nil || w.Node == nil || w.Node.StableID != "receiver" || w.UserProfile == nil || !w.Node.Hostinfo.Valid() || w.Node.Hostinfo.ShareeNode() ||
		w.Node.Hostinfo.Hostname() != "" || w.UserProfile.LoginName != "" || len(w.Node.Addresses) != 1 || w.Node.Addresses[0].Addr() != ip {
		t.Fatal("receiver proof")
	}
	raw, err := readLocalCore(ctx, lc, "status")
	if err != nil {
		t.Fatal("status")
	}
	sample, err := lite.ParseStatus(raw, "network")
	clear(raw)
	if err != nil || sample.Binding.NodeID != "source" || len(sample.Peers) != 1 || sample.Peers[0].PeerNodeID != "target" ||
		sample.Peers[0].Presence.MachineName != "test" {
		t.Fatal("filtered sample")
	}
	frame, err := readFullCore(ctx, lc, "source")
	if err != nil || frame.Source == "" || frame.Self != "source" || len(frame.Peers) != 0 {
		t.Fatal("full frame")
	}
}
