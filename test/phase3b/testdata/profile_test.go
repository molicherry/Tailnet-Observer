//go:build integration && with_gvisor && !no_tailscale

// This file is mounted into the pinned FlClash core by go test -overlay.
// Test only the subscription -> parsed state -> merge -> outbound options
// path. Do not construct a proxy, activate an inbound or load a real profile.
package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/metacubex/mihomo/adapter/outbound"
	"github.com/metacubex/mihomo/common/structure"
	"github.com/metacubex/mihomo/config"
)

// Synthetic, deliberately unusable credential marker. Check both spellings
// used by the direct grant and the proxy decoder without logging the value.
func TestObserverPrivateProfile(t *testing.T) {
	const prefix = "synthetic-profile-marker"
	for _, style := range []string{"snake", "kebab"} {
		join := "_"
		if style == "kebab" {
			join = "-"
		}
		path := filepath.Join(t.TempDir(), "fixture.yaml")
		for _, mode := range []string{"enabled", "rotated", "bootstrap", "reference", "disabled", "removed"} {
			t.Run(style+"/"+mode, func(t *testing.T) {
				endpoint := "100.64.0.2"
				marker := prefix + "-first"
				if mode != "enabled" {
					endpoint = "100.64.0.3"
					marker = prefix + "-next"
				}
				obs := map[string]any{"enabled": mode != "disabled", "mode": "passive", "transport": "tailnet", "server": "http://" + endpoint + ":8080", "server" + join + "node" + join + "id": "test-server", "server" + join + "tailnet" + join + "ip": endpoint, "token": marker}
				if mode == "bootstrap" || mode == "reference" {
					delete(obs, "token")
					if mode == "bootstrap" {
						obs["bootstrap"+join+"token"] = marker
					} else {
						obs["token"+join+"ref"] = "eb-0123456789abcdef0123456789abcdef"
					}
					obs["mode"] = "adaptive"
					obs["focus"+join+"peer"+join+"ids"] = "one,two"
					obs["derp"+join+"after"+join+"seconds"] = 60
					obs["public"+join+"fallback"+join+"enabled"] = true
					obs["public"+join+"fallback"+join+"url"] = "https://upload.example.com"
				}
				rule := map[string]any{"name": "fixture", "network": "tcp", "listen": ":19090", "target": "127.0.0.1:18080", "max" + join + "connections": 2, "idle" + join + "timeout": 9}
				proxy := map[string]any{"type": "tailscale", "name": "synthetic-outbound", "inbounds": []any{rule}}
				if mode != "removed" {
					proxy["observer"] = obs
				}
				raw, err := json.Marshal(proxy)
				if err != nil {
					t.Fatal("encode fixture")
				}
				profile := []byte(fmt.Sprintf("proxies:\n  - %s\nrules:\n  - MATCH,synthetic-outbound\n", raw))
				if err := os.WriteFile(path, profile, 0600); err != nil {
					t.Fatal("prepare fixture")
				}
				params := PathParams{Path: path}
				if handleValidateConfig(params) != nil {
					t.Fatal("invalid config")
				}
				base, err := handleGetProfileBase(params)
				if err != nil || base == nil || base.Proxies != 1 || base.Rules != 1 {
					t.Fatal("read profile base")
				}
				view, err := json.Marshal(base)
				if err != nil || bytes.Contains(view, []byte(prefix)) {
					t.Fatal("private proxy detail in base")
				}
				doc, err := mergeProfileBase(&SetupBase{Path: path, Overlay: "{}"})
				if err != nil {
					t.Fatal("merge profile")
				}
				merged := config.DefaultRawConfig()
				if err := doc.Decode(merged); err != nil || len(merged.Proxy) != 1 || len(merged.Rule) != 1 || merged.Rule[0] != "MATCH,synthetic-outbound" {
					t.Fatal("merge changed proxy or rules")
				}
				var options outbound.TailscaleOption
				decoder := structure.NewDecoder(structure.Option{TagName: "proxy", WeaklyTypedInput: true, KeyReplacer: structure.DefaultKeyReplacer})
				if err := decoder.Decode(merged.Proxy[0], &options); err != nil {
					t.Fatal("decode proxy")
				}
				if len(options.Inbounds) != 1 {
					t.Fatal("missing independent inbound")
				}
				r := options.Inbounds[0]
				if r.Name != "fixture" || r.Network != "tcp" || r.Listen != ":19090" || r.Target != "127.0.0.1:18080" || r.MaxConnections != 2 || r.IdleTimeout != 9 || r.AllowLAN || r.Funnel {
					t.Fatal("unexpected inbound options")
				}
				o := options.Observer
				if mode == "removed" {
					if o != nil {
						t.Fatal("removed observer restored")
					}
				} else if o == nil || o.Enabled != (mode != "disabled") || o.Mode != obs["mode"] || o.Transport != "tailnet" || o.Server != obs["server"] || o.ServerTailnetIP != endpoint || o.ServerNodeID != "test-server" || o.Validate() != nil {
					t.Fatal("observer options were lost")
				} else if mode == "bootstrap" || mode == "reference" {
					if o.Token != "" || mode == "bootstrap" && (o.BootstrapToken != marker || o.TokenRef != "") || mode == "reference" && (o.TokenRef != "eb-0123456789abcdef0123456789abcdef" || o.BootstrapToken != "") ||
						o.FocusPeerIDs != "one,two" || o.DERPAfterSeconds != 60 || !o.PublicFallbackEnabled || o.PublicFallbackURL != "https://upload.example.com" {
						t.Fatal("private policy changed during profile merge")
					}
				} else if o.Token != marker || o.BootstrapToken != "" || o.TokenRef != "" || o.PublicFallbackEnabled {
					t.Fatal("direct profile changed")
				}
				after, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(after, profile) {
					t.Fatal("input subscription changed")
				}
			})
		}
	}
}
