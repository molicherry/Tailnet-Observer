package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"runtime/debug"
	"strings"
	"testing"

	bom "github.com/molicherry/Tailnet-Observer/scripts/internal/cyclonedx"
)

func mobileInfo() *debug.BuildInfo {
	b := sampleInfo()
	b.Main.Path, b.Path = "gobind", "gobind/gobind"
	b.Settings = []debug.BuildSetting{
		{Key: "GOOS", Value: "android"}, {Key: "GOARCH", Value: "arm64"}, {Key: "CGO_ENABLED", Value: "1"},
		{Key: "-buildmode", Value: "c-shared"}, {Key: "-tags", Value: "with_gvisor"}, {Key: "-trimpath", Value: "true"},
	}
	local := func(module, version, suffix string) *debug.Module {
		return &debug.Module{Path: module, Version: version, Replace: &debug.Module{
			Path: "X:\\private-path-canary\\project" + strings.ReplaceAll(suffix, "/", "\\"), Version: "(devel)",
		}}
	}
	b.Deps = []*debug.Module{
		local(outerCore, "v0.0.0-00010101000000-000000000000", "/build/arm64-check/flclash/core"),
		local(embedded, "v0.0.0-00010101000000-000000000000", "/build/arm64-check/flclash/core/Clash.Meta"),
		local(metaTS, "v0.0.0-20260821153257-ff0ecd818181", "/build/arm64-check/metacubex-tailscale"),
		local(observer, "v0.0.0", ""),
		b.Deps[2],
	}
	return b
}

func TestAndroidLibraryInventory(t *testing.T) {
	for _, name := range []string{"libclash.so", "libgojni.so"} {
		info := mobileInfo()
		win, err := inventory(name, [32]byte{1}, info)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range info.Deps {
			if r := d.Replace; r != nil {
				r.Path = strings.ReplaceAll(strings.TrimPrefix(r.Path, "X:"), "\\", "/")
			}
		}
		linux, err := inventory(name, [32]byte{1}, info)
		if err != nil || !bytes.Equal(linux, win) || bytes.Contains(win, []byte("private-path-canary")) {
			t.Fatal("build location reached the inventory")
		}
		var doc bom.Document
		if err := json.Unmarshal(win, &doc); err != nil {
			t.Fatal(err)
		}
		if doc.Metadata.Component.Type != "library" || doc.Metadata.Component.Name != name ||
			len(doc.Components) != 5 || doc.Compositions[0].Aggregate != "incomplete" {
			t.Fatal("wrong mobile scope")
		}
		var locals int
		for _, c := range doc.Components {
			for _, p := range c.Properties {
				if p.Name == "go:source" && p.Value == "local-replacement" {
					if c.Version != "" {
						t.Fatal("local component claims a release")
					}
					locals++
				}
			}
		}
		if locals != 4 {
			t.Fatal("lost mobile replacements")
		}
	}
}

func TestRejectMobileBuild(t *testing.T) {
	for name, edit := range map[string]func(*debug.BuildInfo){
		"missing":    func(b *debug.BuildInfo) { b.Deps = b.Deps[1:] },
		"nil":        func(b *debug.BuildInfo) { b.Deps[2] = nil },
		"duplicate":  func(b *debug.BuildInfo) { b.Deps = append(b.Deps, b.Deps[0]) },
		"relative":   func(b *debug.BuildInfo) { b.Deps[3].Replace.Path = "../.." },
		"other-tree": func(b *debug.BuildInfo) { b.Deps[3].Replace.Path = "/different" },
		"misplaced":  func(b *debug.BuildInfo) { b.Deps[1].Replace.Path = b.Deps[0].Replace.Path + "/Other" },
		"traversal":  func(b *debug.BuildInfo) { b.Deps[0].Replace.Path += "/dir/.." },
		"unpatched":  func(b *debug.BuildInfo) { b.Deps[1].Replace = nil },
		"other-pin":  func(b *debug.BuildInfo) { b.Deps[2].Version = "v1.0.0" },
		"official":   func(b *debug.BuildInfo) { b.Deps[4].Path = "tailscale.com" },
		"unexpected": func(b *debug.BuildInfo) { b.Deps[4].Replace = b.Deps[3].Replace },
		"chain":      func(b *debug.BuildInfo) { b.Deps[0].Replace.Replace = b.Deps[1].Replace },
		"arch":       func(b *debug.BuildInfo) { b.Settings[1].Value = "amd64" },
		"cgo":        func(b *debug.BuildInfo) { b.Settings[2].Value = "0" },
		"mode":       func(b *debug.BuildInfo) { b.Settings[3].Value = "exe" },
		"tags":       func(b *debug.BuildInfo) { b.Settings[4].Value += ",no_tailscale" },
		"trim":       func(b *debug.BuildInfo) { b.Settings[5].Value = "false" },
		"wrong-main": func(b *debug.BuildInfo) { b.Path = "gobind/tool" },
	} {
		t.Run(name, func(t *testing.T) {
			b := mobileInfo()
			edit(b)
			if out, err := inventory("libclash.so", [32]byte{}, b); !errors.Is(err, errInfo) || out != nil {
				t.Fatal("mismatched library accepted")
			}
		})
	}
	for _, trial := range []struct {
		name string
		info *debug.BuildInfo
	}{{"libclash.so", sampleInfo()}, {"tailscaled", mobileInfo()}, {"libother.so", mobileInfo()}} {
		if _, err := inventory(trial.name, [32]byte{}, trial.info); !errors.Is(err, errInfo) {
			t.Fatal("unexpected binary type accepted")
		}
	}
}
