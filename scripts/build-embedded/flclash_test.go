package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProfileMustRunAllCases(t *testing.T) {
	var log strings.Builder
	for _, style := range []string{"snake", "kebab"} {
		for _, mode := range []string{"enabled", "rotated", "disabled", "removed"} {
			fmt.Fprintf(&log, `{"Package":"core","Action":"pass","Test":"TestObserverPrivateProfile/%s/%s"}`+"\n", style, mode)
		}
	}
	data := log.String()
	if err := checkProfileResults(strings.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", data + "{", strings.Replace(data, "pass", "skip", 1), strings.Replace(data, "disabled", "enabled", 1), strings.Replace(data, "core", "unrelated", 1)} {
		if checkProfileResults(strings.NewReader(bad)) == nil {
			t.Fatal("accepted incomplete profile coverage")
		}
	}
}

func TestFlClashCoreOnly(t *testing.T) {
	for _, name := range appCore.patches {
		patch, err := os.ReadFile(filepath.Join("..", "..", "upstream", "flclash", name))
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for _, line := range strings.Split(strings.ReplaceAll(string(patch), "\r\n", "\n"), "\n") {
			if strings.HasPrefix(line, "diff --git ") {
				if line != "diff --git a/core/go.mod b/core/go.mod" && line != "diff --git a/core/go.sum b/core/go.sum" {
					t.Fatalf("unexpected FlClash change: %s", line)
				}
				seen[line] = true
			}
			if strings.HasPrefix(line, "+replace ") || strings.Contains(line, "../../../..") {
				t.Fatal("local replacement in release patch")
			}
		}
		if len(seen) != 2 {
			t.Fatal("incomplete FlClash patch")
		}
	}
}

func TestFlClashTransport(t *testing.T) {
	const core = "core/mobile\ngithub.com/metacubex/mihomo/adapter/outbound\n"
	const server = "github.com/metacubex/tailscale/tsnet\n"
	const writer = "github.com/molicherry/Tailnet-Observer/integrations/embedded\n"
	for _, v := range []struct {
		raw         string
		enabled, ok bool
	}{
		{core + server + writer, true, true}, {core, false, true},
		{core + server, true, false}, {core + writer, true, false}, {server + writer, true, false},
		{core + server + writer, false, false}, {core + writer, false, false},
		{core + server + writer + "tailscale.com/tsnet", true, false},
		{core + "tailscale.com/wgengine/magicsock", false, false},
	} {
		if ok := checkMobileDeps(v.raw, v.enabled) == nil; ok != v.ok {
			t.Errorf("enabled=%t expected=%t", v.enabled, v.ok)
		}
	}
}
