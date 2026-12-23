//go:build integration && observer_web && observer_setup_lab

package main

import (
	"context"
	"errors"
	"net"
	"os/user"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Only for a disposable, diskless offline guest. These opt-in tests consume
// real systemd installation offers. Never run them on a deployed receiver.
func requireSetupLab(t *testing.T) {
	t.Helper()
	devices, err := net.Interfaces()
	if err != nil || len(devices) != 1 || devices[0].Flags&net.FlagLoopback == 0 {
		t.Fatal("requires loopback only")
	}
	u, err := user.Current()
	if err != nil || u.Username != "observer-server" || !serviceAccount() || !rootPath("/run/observer-disposable-lab", unix.S_IFREG) {
		t.Fatal("requires a disposable test guest and dedicated service user")
	}
}

func TestOfflinePreparedFull(t *testing.T) {
	requireSetupLab(t)
	if v := (linuxFullInstaller{}).Inspect(t.Context()); v.State != "installed" {
		t.Fatal("cannot see the actual installed Full from Server", v.State)
	}
	p, err := planInit("/var/lib/observer-server", modeAuto, detectServerMode)
	if err != nil || !p.first || p.mode != modeHost || p.dir() != "/var/lib/observer-server/host" {
		t.Fatal("auto-pairing failed to select the installed host")
	}
}

// With an unpaired core, verify the fixed socket and peer credentials under
// the actual systemd restrictions. It must not be usable as a listener yet.
func TestOfflineHostAPI(t *testing.T) {
	devices, err := net.Interfaces()
	if err != nil || len(devices) != 2 || !serviceAccount() || !rootPath("/run/observer-disposable-lab", unix.S_IFREG) {
		t.Fatal("requires isolated TUN fixture")
	}
	for _, dev := range devices {
		if dev.Flags&net.FlagLoopback == 0 && dev.Name != linuxDevice {
			t.Fatal("unexpected network interface")
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	sys := linuxHost()
	st, err := sys.api.StatusWithoutPeers(ctx)
	if err != nil || st.BackendState != "NeedsLogin" {
		t.Fatal("verified system socket unavailable")
	}
	if _, err := sys.api.GetPrefs(ctx); err != nil {
		t.Fatal("read-only preferences unavailable")
	}
	if _, err := sys.snapshot(ctx, false); err == nil {
		t.Fatal("unpaired host accepted")
	}
	if data, err := readLocalCore(ctx, hostClient(allowedHostSample), "status"); err != nil || len(data) == 0 {
		t.Fatal("local status adapter unavailable")
	} else {
		clear(data)
	}
}

func TestOfflineRevokedFull(t *testing.T) {
	requireSetupLab(t)
	i := linuxFullInstaller{}
	if v := i.Inspect(t.Context()); v.State != "review" || v.Offer != "" {
		t.Fatal("revoked offer still actionable", v.State)
	}
}

func TestOfflineFullSocket(t *testing.T) {
	requireSetupLab(t)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	i := linuxFullInstaller{}
	v := i.Inspect(ctx)
	if v.State != "ready" || len(v.Offer) != 32 {
		t.Fatal("expected ready, got", v.State)
	}
	wrong := strings.Repeat("a", 32)
	if wrong == v.Offer {
		wrong = strings.Repeat("b", 32)
	}
	if !errors.Is(i.Prepare(ctx, wrong), errLocalInstall) || i.Inspect(ctx) != v {
		t.Fatal("stale request consumed current permission")
	}
	var count atomic.Int32
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if i.Prepare(ctx, v.Offer) == nil {
				count.Add(1)
			}
		})
	}
	wg.Wait()
	if count.Load() != 1 {
		t.Fatal("expected exactly one accepted request, got", count.Load())
	}
	for {
		state := i.Inspect(ctx).State
		if state == "installed" {
			break
		}
		if state != "installing" {
			t.Fatal("unexpected receipt", state)
		}
		select {
		case <-ctx.Done():
			t.Fatal("no completion marker")
		case <-time.After(100 * time.Millisecond):
		}
	}
	if i.Prepare(ctx, v.Offer) == nil {
		t.Fatal("consumed offer reusable")
	}
	if m, err := detectServerMode(); err != nil || m != modeHost {
		t.Fatal("prepared Full was ignored")
	}
}
