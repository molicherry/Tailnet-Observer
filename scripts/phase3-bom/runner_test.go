package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

func runnerExample(arch string) *debug.BuildInfo {
	values := map[string]string{
		"GOOS": "linux", "GOARCH": arch, "CGO_ENABLED": "0", "-buildmode": "exe", "-compiler": "gc",
		"-trimpath": "true", "-tags": "ts_omit_logtail", "DefaultGODEBUG": "must-not-export",
	}
	if arch == "amd64" {
		values["GOAMD64"] = "v1"
	} else {
		values["GOARM64"] = "v8.0"
	}
	i := &debug.BuildInfo{GoVersion: pinned.OfficialGo, Path: runnerModule + "/cmd/observer-derp-runner",
		Main: debug.Module{Path: runnerModule, Version: "(devel)"}}
	for k, v := range values {
		i.Settings = append(i.Settings, debug.BuildSetting{Key: k, Value: v})
	}
	return i
}

func TestRunnerBuildSettings(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		i := runnerExample(arch)
		if !runnerMetadata(arch, i) || runnerMetadata("386", i) || runnerMetadata(arch, nil) {
			t.Fatal("unexpected platform decision")
		}
		if _, err := goInventory(runnerName, [32]byte{}, i); !errors.Is(err, errInfo) {
			t.Fatal("generic inventory accepted an empty module table")
		}
		c, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := runnerInventory(c, arch, nil, i); !errors.Is(err, context.Canceled) {
			t.Fatal("did not respect cancellation", err)
		}
		for idx, s := range i.Settings {
			if s.Key != "DefaultGODEBUG" {
				i.Settings[idx].Value = "wrong"
				if runnerMetadata(arch, i) {
					t.Fatal("wrong setting accepted", s.Key)
				}
				i.Settings[idx] = s
				m := *i
				m.Settings = append([]debug.BuildSetting{}, i.Settings[:idx]...)
				m.Settings = append(m.Settings, i.Settings[idx+1:]...)
				if runnerMetadata(arch, &m) {
					t.Fatal("missing setting accepted", s.Key)
				}
			}
			m := *i
			m.Settings = append(m.Settings, s)
			if runnerMetadata(arch, &m) {
				t.Fatal("duplicate setting accepted", s.Key)
			}
		}
		for _, edit := range []func(*debug.BuildInfo){
			func(i *debug.BuildInfo) { i.Main.Path += "/other" },
			func(i *debug.BuildInfo) { i.Main.Version = "v0.0.1" },
			func(i *debug.BuildInfo) { i.Main.Replace = &debug.Module{} },
			func(i *debug.BuildInfo) { i.Path = runnerModule + "/cmd/observer-derp-manager" },
			func(i *debug.BuildInfo) { i.GoVersion = "go1.0.0" },
			func(i *debug.BuildInfo) {
				i.Deps = []*debug.Module{{Path: "example.invalid/unexpected", Version: "v1.2.3"}}
			},
			func(i *debug.BuildInfo) {
				i.Settings = append(i.Settings, debug.BuildSetting{Key: "-race", Value: "true"})
			},
		} {
			bad := runnerExample(arch)
			edit(bad)
			if _, err := runnerInventory(t.Context(), arch, nil, bad); !errors.Is(err, errInfo) {
				t.Fatal("invalid metadata reached build stage", err)
			}
		}
		if raw, err := runnerDocument(arch, [32]byte{4}, 2).Marshal(); err != nil || !bytes.Contains(raw, []byte(`"name": "stdlib"`)) || !bytes.Contains(raw, []byte(`"aggregate": "incomplete"`)) || !bytes.Contains(raw, []byte(pinned.OfficialGo)) || bytes.Contains(raw, []byte("must-not-export")) {
			t.Fatal("missing or excessive inventory evidence", err)
		}
	}
}

func TestRunnerGraph(t *testing.T) {
	rows := []string{"std runtime", "std os", "std vendor/golang.org/x/net/dns/dnsmessage"}
	for _, p := range []string{"cmd/observer-derp-runner", "internal/derpipc", "internal/runner", "pkg/protocol", "pkg/protocol/derp"} {
		rows = append(rows, "main "+runnerModule+" "+runnerModule+"/"+p)
	}
	graph := strings.Join(rows, "\n") + "\n"
	for _, s := range []string{graph, strings.ReplaceAll(graph, "\n", "\r\n")} {
		if n, err := runnerGraph([]byte(s)); n != 3 || err != nil {
			t.Fatal(n, err)
		}
	}
	for _, s := range []string{"", graph[:len(graph)-1], graph + "external\n", graph + "unknown\n", graph + "std example.invalid/package\n", graph + "std ../path\n", graph + "\n", graph + "main " + runnerModule + " " + runnerModule + "/cmd/not-runner\n", strings.Replace(graph, "main "+runnerModule, "main other", 1)} {
		if _, err := runnerGraph([]byte(s)); !errors.Is(err, errRunner) {
			t.Fatal("accepted incorrect graph")
		}
	}
	for idx, row := range rows {
		if _, err := runnerGraph([]byte(graph + row + "\n")); !errors.Is(err, errRunner) {
			t.Fatal("duplicate", idx)
		}
		if idx != 2 {
			if _, err := runnerGraph([]byte(strings.Replace(graph, row+"\n", "", 1))); !errors.Is(err, errRunner) {
				t.Fatal("missing", idx)
			}
		}
	}
	var b runnerOutput
	if n, err := b.Write(make([]byte, 64<<10)); err != nil || n != 64<<10 {
		t.Fatal(n, err)
	}
	if n, err := b.Write([]byte("x")); n != 0 || !errors.Is(err, errRunner) {
		t.Fatal(n, err)
	}
}

func TestRunnerOptIn(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "inventory")
	src := filepath.Join(dir, runnerName)
	for _, args := range [][]string{
		{"-in", src, "-runner-rebuild", "386"},
		{"-in", src, "-runner-rebuild", "../amd64"},
		{"-in", src, "-runner-rebuild", "amd64", "-runner-rebuild", "amd64"},
		{"-in", src, "-runner-rebuild", "amd64", "-member", "bin/tailscale"},
		{"-in", src, "-runner-rebuild", "amd64", "-desktop-lock", "hidden"},
		{"-in", src, "-runner-rebuild", "amd64", "-web-root", "hidden"},
		{"-in", src + ".other", "-runner-rebuild", "amd64"},
		{"-android-full", src, "-runner-rebuild", "amd64"},
	} {
		var diag bytes.Buffer
		if code := command(t.Context(), append(args, "-out", out), &diag); code != 2 || strings.Contains(diag.String(), dir) || strings.Contains(diag.String(), "hidden") {
			t.Fatal(code, diag.String())
		}
	}
	if _, err := os.Lstat(out); !os.IsNotExist(err) {
		t.Fatal("unexpected output")
	}
}
