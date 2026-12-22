package main

import (
	"runtime/debug"
	"testing"
)

func TestProxyBuildMetadata(t *testing.T) {
	fixture := func() *debug.BuildInfo {
		return &debug.BuildInfo{
			GoVersion: "go1.27.4", Path: "github.com/metacubex/mihomo",
			Main: debug.Module{Path: "github.com/metacubex/mihomo"},
			Settings: []debug.BuildSetting{
				{Key: "GOOS", Value: "linux"}, {Key: "GOARCH", Value: "amd64"},
				{Key: "CGO_ENABLED", Value: "0"}, {Key: "-tags", Value: "with_gvisor"}, {Key: "-trimpath", Value: "true"},
			},
			Deps: []*debug.Module{
				{Path: "github.com/metacubex/tailscale", Version: "v0.0.0-20260821153257-ff0ecd818181", Replace: &debug.Module{Path: "../metacubex-tailscale"}},
				{Path: "github.com/molicherry/Tailnet-Observer", Version: "v0.0.0", Replace: &debug.Module{Path: "../../.."}},
			},
		}
	}
	if err := checkProxyBuild(fixture(), "linux", "amd64"); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*debug.BuildInfo){
		"other-arch":     func(b *debug.BuildInfo) { b.Settings[1].Value = "arm64" },
		"wrong-main":     func(b *debug.BuildInfo) { b.Main.Path = "example.invalid/fixture" },
		"tags":           func(b *debug.BuildInfo) { b.Settings[3].Value = "with_gvisor,no_tailscale" },
		"missing-writer": func(b *debug.BuildInfo) { b.Deps = b.Deps[:1] },
		"unpatched":      func(b *debug.BuildInfo) { b.Deps[0].Replace = nil },
		"other-revision": func(b *debug.BuildInfo) { b.Deps[0].Version = "v1.0.0" },
		"other-core":     func(b *debug.BuildInfo) { b.Deps = append(b.Deps, &debug.Module{Path: "tailscale.com"}) },
		"wrong-binding":  func(b *debug.BuildInfo) { b.Deps[1].Replace.Path = ".." },
	} {
		t.Run(name, func(t *testing.T) {
			b := fixture()
			mutate(b)
			if checkProxyBuild(b, "linux", "amd64") == nil {
				t.Fatal("accepted incorrect program")
			}
		})
	}
}
