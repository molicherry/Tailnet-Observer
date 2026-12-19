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
		for _, mode := range []string{"enabled", "rotated", "bootstrap", "reference", "disabled", "removed"} {
			fmt.Fprintf(&log, `{"Package":"core","Action":"pass","Test":"TestObserverPrivateProfile/%s/%s"}`+"\n", style, mode)
		}
	}
	data := log.String()
	if err := checkProfileResults(strings.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(data), "\n") {
		if checkProfileResults(strings.NewReader(strings.Replace(data, line, "", 1))) == nil {
			t.Fatal("accepted an omitted profile test")
		}
	}
	for _, bad := range []string{"", data + "{", data + data, strings.Replace(data, "pass", "skip", 1), strings.Replace(data, "disabled", "enabled", 1), strings.Replace(data, "core", "unrelated", 1)} {
		if checkProfileResults(strings.NewReader(bad)) == nil {
			t.Fatal("accepted incomplete profile coverage")
		}
	}
}

func TestFlClashCoreOnly(t *testing.T) {
	// Each pinned patch has its own exact list. The socket callback belongs
	// to the Go host. No Flutter UI, Java bridge or Gradle file is eligible.
	expected := []struct {
		name  string
		files []string
	}{
		{"0001-embedded-core-dependencies.patch", []string{"core/go.mod", "core/go.sum"}},
		{"0002-protected-observer-network.patch", []string{"core/lib.go"}},
	}
	if len(appCore.patches) != len(expected) {
		t.Fatal("incomplete or unexpected FlClash patch chain")
	}
	for i, name := range appCore.patches {
		if name != expected[i].name {
			t.Fatal("unexpected FlClash patch order")
		}
		patch, err := os.ReadFile(filepath.Join("..", "..", "upstream", "flclash", name))
		if err != nil {
			t.Fatal(err)
		}
		headers := make(map[string]bool)
		for _, file := range expected[i].files {
			headers["diff --git a/"+file+" b/"+file] = true
			headers["--- a/"+file] = true
			headers["+++ b/"+file] = true
		}
		for _, line := range strings.Split(strings.ReplaceAll(string(patch), "\r\n", "\n"), "\n") {
			if strings.HasPrefix(line, "diff ") || strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") ||
				strings.HasPrefix(line, "rename ") || strings.HasPrefix(line, "copy ") {
				if !headers[line] {
					t.Fatalf("unexpected FlClash change: %s", line)
				}
				delete(headers, line)
			}
			if strings.HasPrefix(line, "+replace ") || strings.Contains(line, "../../../..") {
				t.Fatal("local replacement in release patch")
			}
		}
		if len(headers) != 0 {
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
