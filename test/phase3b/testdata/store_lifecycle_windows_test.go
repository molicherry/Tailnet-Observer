//go:build integration && windows && ts_omit_logtail && with_gvisor && !no_tailscale

package outbound

import (
	"context"
	"flag"
	"fmt"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/log"
	"github.com/metacubex/tailscale/ipn/store/mem"
	"github.com/metacubex/tailscale/net/netns"
)

var labControl = flag.String("lab-control", "", "loopback test control")
var labLife = flag.String("lab-life", "", "ephemeral, memory or stable")

func TestLabStoreShutdown(t *testing.T) {
	ctl, err := netip.ParseAddrPort(strings.TrimPrefix(*labControl, "http://"))
	if err != nil || ctl.Addr() != netip.AddrFrom4([4]byte{127, 0, 0, 1}) || ctl.Port() == 0 || *labControl != "http://"+ctl.String() || (*labLife != "ephemeral" && *labLife != "memory" && *labLife != "stable") {
		t.Fatal("loopback fixture required")
	}
	ephemeral := *labLife == "ephemeral"
	home := C.Path.HomeDir()
	C.SetHomeDir(t.TempDir())
	defer C.SetHomeDir(home)
	log.SetLevel(log.SILENT)
	netns.SetEnabled(false)
	defer netns.SetEnabled(true)
	ctx, stop := context.WithTimeout(t.Context(), 70*time.Second)
	defer stop()
	state := new(mem.Store)
	first := ""
	for round := 0; round < 2; round++ {
		result := func() string {
			disabled := false
			out, err := NewTailscale(TailscaleOption{Name: "cycle", Hostname: "cycle", ControlURL: *labControl, StateDir: "fixture", Ephemeral: ephemeral, AcceptRoutes: &disabled})
			if err != nil {
				t.Fatal("cannot create outbound")
			}
			var ended, attempted atomic.Bool
			out.server.Logf = func(format string, args ...any) {
				if strings.Contains(format, "logged out ephemeral node on shutdown") {
					ended.Store(true)
					attempted.Store(true)
				}
				if strings.Contains(format, "failed to log out ephemeral node on shutdown") {
					attempted.Store(true)
				}
			}
			out.server.UserLogf = func(string, ...any) {}
			if *labLife != "stable" {
				out.server.Store = state
			}
			defer func() {
				if err := out.Close(); err != nil {
					t.Error("close failed")
				}
				fmt.Printf("STORE round=%d logout_attempted=%t logout_confirmed=%t\n", round, attempted.Load(), ended.Load())
				if attempted.Load() != ephemeral || ended.Load() != ephemeral {
					t.Error("unexpected automatic logout behavior")
				}
			}()
			wait, cancel := context.WithTimeout(ctx, 28*time.Second)
			defer cancel()
			err = out.ensureStarted(wait)
			if *labLife == "memory" {
				// This pin explicitly disallows mem.Store without ephemeral
				// registration. Only this exact pre-start rejection is evidence.
				if err == nil || err.Error() != "tsnet: in-memory store is only supported for Ephemeral nodes" || out.serverStarted {
					t.Fatal("missing expected store guard")
				}
				fmt.Println("STORE refused_non_ephemeral_memory=true")
				return ""
			}
			if err != nil {
				t.Fatal("start failed")
			}
			lc, err := out.server.LocalClient()
			if err != nil {
				t.Fatal("local status unavailable")
			}
			tick := time.NewTicker(75 * time.Millisecond)
			defer tick.Stop()
			for {
				st, err := lc.StatusWithoutPeers(wait)
				if err == nil && st != nil {
					if st.BackendState == "Running" && st.Self != nil && st.Self.ID != "" {
						return string(st.Self.ID)
					}
					if round == 1 && ephemeral && (st.BackendState == "NeedsLogin" || st.AuthURL != "") {
						fmt.Println("STORE next_needs_login=true")
						return ""
					}
				}
				select {
				case <-wait.Done():
					t.Fatal("no test network status")
				case <-tick.C:
				}
			}
		}()
		if *labLife == "memory" {
			break
		}
		if round == 0 {
			first = result
		} else {
			fmt.Printf("STORE same_identity=%t\n", first != "" && result == first)
			if ephemeral && result != "" {
				t.Fatal("expected fresh login after verified automatic logout")
			}
			if !ephemeral && (first == "" || result != first) {
				t.Fatal("persistent test identity changed")
			}
		}
	}
	if !t.Failed() {
		fmt.Println("STORE verified=" + *labLife)
	}
}
