//go:build integration && linux && with_gvisor && !no_tailscale

// External test package so the receiver can use the pinned config parser
// and executor without introducing a dependency cycle into the product.
package outbound_test

import (
	"testing"

	"github.com/metacubex/mihomo/adapter/outbound"
	"github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub/executor"
	"github.com/metacubex/mihomo/log"
	"github.com/metacubex/mihomo/tunnel"
)

func TestIsolatedMihomoProfile(t *testing.T) {
	outbound.ExerciseProfileLab(t, func(mapping map[string]any, broken bool) (C.Proxy, func(), error) {
		raw := config.DefaultRawConfig()
		raw.LogLevel = log.SILENT
		raw.Profile.StoreSelected = false
		raw.Profile.StoreFakeIP = false
		if mapping != nil {
			raw.Proxy = []map[string]any{mapping}
		}
		if broken {
			// This must fail AFTER the candidate outbound has been parsed.
			raw.Rule = []string{"MATCH,missing-fixture-outbound"}
		}
		cfg, err := config.ParseRawConfig(raw)
		if err != nil {
			return nil, nil, err
		}
		if cfg.General.Tun.Enable || cfg.General.AllowLan || cfg.NTP.Enable || cfg.IPTables.Enable ||
			cfg.DNS.Enable || cfg.General.GeoAutoUpdate || len(cfg.Listeners) != 0 || len(cfg.Tunnels) != 0 {
			t.Fatal("unexpected profile defaults")
		}
		p := cfg.Proxies["isolated"]
		return p, func() {
			executor.ApplyConfig(cfg, false)
			if tunnel.Proxies()["isolated"] != p {
				t.Fatal("profile was not published")
			}
		}, nil
	}, executor.Shutdown)
}
