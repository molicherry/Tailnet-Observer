package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"

	bom "github.com/molicherry/Tailnet-Observer/scripts/internal/cyclonedx"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

func TestCommandDiagnostics(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, serverName)
	dest := filepath.Join(dir, "unused.json")
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"-help"}, 0},
		{[]string{"-apk", src, "-out", dest}, 1},
		{[]string{"-android-full", src, "-out", dest}, 1},
		{[]string{"-android-full", src, "-in", src, "-out", dest}, 2},
		{[]string{"-android-full", src, "-apk", src, "-out", dest}, 2},
		{[]string{"-android-full", src, "-android-full", src, "-check", dest}, 2},
		{[]string{"-android-full", src, "-member", fullAPKCore, "-out", dest}, 2},
		{[]string{"-android-full", src, "-web-root", dir, "-out", dest}, 2},
		{[]string{"-android-full", src, "-desktop-lock", dir, "-out", dest}, 2},
		{[]string{"-apk=", "-out", dest}, 2},
		{[]string{"-apk", src, "-in", src, "-out", dest}, 2},
		{[]string{"-apk", src, "-apk", src, "-out", dest}, 2},
		{[]string{"-apk", src, "-member", apkCore, "-check", dest}, 2},
		{[]string{"-apk", src, "-web-root", dir, "-out", dest}, 2},
		{[]string{"-apk", src, "-desktop-lock", dir, "-out", dest}, 2},
		{[]string{"-in", src, "-out", dest}, 1},
		{[]string{"-in", src, "-out", dest, "-web-root", dir, "-desktop-lock", dir}, 2},
		{[]string{"-in", src, "-out", dest, "-web-root="}, 2},
		{[]string{"-in", src, "-out", dest, "-web-root", dir, "-web-root", dir}, 2},
		{[]string{"-in", src, "-out", dest, "-unknown=" + dir}, 2},
		{[]string{"-in", src, "-out", dest, "-check", dest}, 2},
	} {
		var output bytes.Buffer
		if code := command(t.Context(), tc.args, &output); code != tc.code {
			t.Fatalf("exit %d, want %d", code, tc.code)
		}
		if output.Len() == 0 || bytes.Contains(output.Bytes(), []byte(dir)) || bytes.Contains(output.Bytes(), []byte(os.Args[0])) {
			t.Fatal("missing diagnostics or private path disclosed")
		}
		if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("unexpected output file")
		}
	}
}

func inventory(name string, digest [32]byte, info *debug.BuildInfo) ([]byte, error) {
	doc, err := goInventory(name, digest, info)
	if err != nil {
		return nil, err
	}
	return doc.Marshal()
}

func sampleInfo() *debug.BuildInfo {
	sum := "h1:" + base64.StdEncoding.EncodeToString(make([]byte, 32))
	return &debug.BuildInfo{
		GoVersion: "go1.27.4", Path: "example.invalid/team/cmd/observer",
		Main: debug.Module{Path: "example.invalid/team", Version: "(devel)"},
		Deps: []*debug.Module{
			{Path: "example.invalid/renamed", Version: "v1.0.0", Replace: &debug.Module{Path: "example.invalid/new", Version: "v1.3.1+incompatible", Sum: sum}},
			{Path: "github.com/molicherry/Tailnet-Observer", Version: "v0.0.0", Replace: &debug.Module{Path: "../..", Version: "(devel)"}},
			{Path: "example.invalid/ordinary", Version: "v1.2.3", Sum: sum},
		},
		Settings: []debug.BuildSetting{{Key: "GOOS", Value: "linux"}, {Key: "GOARCH", Value: "amd64"}, {Key: "CGO_ENABLED", Value: "0"}, {Key: "-ldflags", Value: "private-flag-canary"}},
	}
}

func TestInventoryPinnedFullTransport(t *testing.T) {
	sample := func() *debug.BuildInfo {
		info := sampleInfo()
		info.Main.Path, info.Path = "tailscale.com", "tailscale.com/cmd/tailscaled"
		info.Settings = append(info.Settings, debug.BuildSetting{Key: "-tags", Value: "ts_omit_logtail,observer_full"})
		name, version, _ := strings.Cut(pinned.TransportModule, "@")
		info.Deps = []*debug.Module{{Path: name, Version: version, Replace: &debug.Module{Path: "./observer-wireguard", Version: "(devel)"}}}
		return info
	}
	for _, osName := range []string{"linux", "windows"} {
		info := sample()
		info.Settings[0].Value = osName
		b, err := inventory("tailscaled", [32]byte{}, info)
		if err != nil || bytes.Contains(b, []byte("./observer-wireguard")) || !bytes.Contains(b, []byte(info.Deps[0].Version)) || !bytes.Contains(b, []byte("local-replacement")) {
			t.Fatal("missing or unsafe Full transport inventory", err)
		}
	}
	for name, edit := range map[string]func(*debug.BuildInfo){
		"package":     func(i *debug.BuildInfo) { i.Path = "tailscale.com/cmd/tailscale" },
		"tag":         func(i *debug.BuildInfo) { i.Settings[len(i.Settings)-1].Value = "observer_full_other" },
		"version":     func(i *debug.BuildInfo) { i.Deps[0].Version = "v0.0.1" },
		"replacement": func(i *debug.BuildInfo) { i.Deps[0].Replace.Path = "../observer-wireguard" },
		"checksum":    func(i *debug.BuildInfo) { i.Deps[0].Sum = "unexpected" },
	} {
		info := sample()
		edit(info)
		if _, err := inventory("tailscaled", [32]byte{}, info); !errors.Is(err, errInfo) {
			t.Errorf("%s: expected metadata rejection, got %v", name, err)
		}
	}
}

func TestInventory(t *testing.T) {
	info := sampleInfo()
	a, err := inventory("sample", [32]byte{1}, info)
	if err != nil {
		t.Fatal(err)
	}
	info.Deps[0], info.Deps[2] = info.Deps[2], info.Deps[0]
	b, err := inventory("sample", [32]byte{1}, info)
	if err != nil || !bytes.Equal(a, b) {
		t.Fatal("order-dependent output")
	}
	if bytes.Contains(a, []byte("../..")) || bytes.Contains(a, []byte("private-flag-canary")) {
		t.Fatal("local build details leaked")
	}
	var doc bom.Document
	if err := json.Unmarshal(a, &doc); err != nil {
		t.Fatal(err)
	}
	app := doc.Metadata.Component
	if doc.Format != "CycloneDX" || doc.Spec != "1.6" || doc.Version != 1 || len(app.Hashes) != 1 || app.Hashes[0].Algorithm != "SHA-256" ||
		app.Hashes[0].Content != "0100000000000000000000000000000000000000000000000000000000000000" || len(doc.Compositions) != 1 ||
		doc.Compositions[0].Aggregate != "incomplete" || doc.Compositions[0].Assemblies[0] != app.Ref || len(doc.Components) != 3 {
		t.Fatal("missing declaration or binary digest")
	}
	fork, ordinary, local := doc.Components[0], doc.Components[1], doc.Components[2]
	if fork.Name != "example.invalid/new" || fork.Version != "v1.3.1+incompatible" || len(fork.Properties) != 3 || fork.Properties[0].Value != "example.invalid/renamed" ||
		ordinary.Version != "v1.2.3" || len(ordinary.Hashes) != 0 || ordinary.Properties[0].Name != "go:module-sum" || local.Version != "" || local.Properties[2].Value != "local-replacement" {
		t.Fatal("module identity was lost")
	}
}

func TestRejectMetadata(t *testing.T) {
	for name, change := range map[string]func(*debug.BuildInfo){
		"missing":           func(i *debug.BuildInfo) { i.Deps = nil },
		"nil":               func(i *debug.BuildInfo) { i.Deps[0] = nil },
		"repeated":          func(i *debug.BuildInfo) { i.Deps = append(i.Deps, i.Deps[0]) },
		"unapproved-local":  func(i *debug.BuildInfo) { i.Deps[1].Replace.Path = "/private/tree" },
		"replacement-chain": func(i *debug.BuildInfo) { i.Deps[0].Replace.Replace = &debug.Module{} },
		"bad-hash":          func(i *debug.BuildInfo) { i.Deps[2].Sum = "h1:invalid" },
		"bad-path":          func(i *debug.BuildInfo) { i.Main.Path = "../private" },
		"unknown-platform":  func(i *debug.BuildInfo) { i.Settings[0].Value = "unknown" },
		"repeated-platform": func(i *debug.BuildInfo) { i.Settings = append(i.Settings, i.Settings[0]) },
		"toolchain":         func(i *debug.BuildInfo) { i.GoVersion = "unknown" },
		"main-version":      func(i *debug.BuildInfo) { i.Main.Version = "v1.0.0" },
		"wrong-arch":        func(i *debug.BuildInfo) { i.Settings[1].Value = "386" },
		"cgo":               func(i *debug.BuildInfo) { i.Settings[2].Value = "1" },
	} {
		t.Run(name, func(t *testing.T) {
			i := sampleInfo()
			change(i)
			if b, err := inventory("sample", [32]byte{}, i); !errors.Is(err, errInfo) || len(b) != 0 {
				t.Fatal("bad metadata accepted")
			}
		})
	}
}

func TestWriteAndCompare(t *testing.T) {
	raw, err := inventory("sample", [32]byte{1}, sampleInfo())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "sample.cdx.json")
	if err := storeOrCompare(t.Context(), raw, path, ""); err != nil {
		t.Fatal(err)
	}
	changed, err := inventory("sample", [32]byte{2}, sampleInfo())
	if err != nil {
		t.Fatal(err)
	}
	if err := storeOrCompare(t.Context(), changed, path, ""); err == nil {
		t.Fatal("overwrote existing inventory")
	}
	if err := storeOrCompare(t.Context(), raw, "", path); err != nil {
		t.Fatal("lost original inventory")
	}
	if err := storeOrCompare(t.Context(), changed, "", path); !errors.Is(err, errMismatch) {
		t.Fatal("wrong binary accepted")
	}
	if err := os.WriteFile(path, raw[:len(raw)-1], 0600); err != nil {
		t.Fatal(err)
	}
	if err := storeOrCompare(t.Context(), raw, "", path); !errors.Is(err, errMismatch) {
		t.Fatal("truncated document accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := storeOrCompare(ctx, raw, "", path); !errors.Is(err, context.Canceled) {
		t.Fatal("comparison ignored cancellation")
	}
}

func TestKitInputs(t *testing.T) {
	makeZip := func(duplicate bool) string {
		t.Helper()
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		for i := 0; i < 2; i++ {
			f, err := w.Create("bin/tailscale")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.Write([]byte("sample")); err != nil {
				t.Fatal(err)
			}
			if !duplicate {
				break
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(t.TempDir(), "kit.zip")
		if err := os.WriteFile(file, buf.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	k := makeZip(false)
	if b, err := program(t.Context(), k, "bin/tailscale"); err != nil || string(b) != "sample" {
		t.Fatal("member read failed")
	}
	for _, s := range []struct{ file, name string }{{k, "bin/../tailscale"}, {k, "bin/tailscaled"}, {makeZip(true), "bin/tailscale"}} {
		if _, err := program(t.Context(), s.file, s.name); !errors.Is(err, errInput) {
			t.Fatal("unexpected kit accepted")
		}
	}
	if _, err := bounded(t.Context(), bytes.NewBufferString("sample"), 5); !errors.Is(err, errInput) {
		t.Fatal("size limit ignored")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := program(ctx, k, "bin/tailscale"); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation ignored")
	}
	out := filepath.Join(t.TempDir(), "out.json")
	if err := run(t.Context(), k, "bin/tailscale", out, "", buildEvidence{}); !errors.Is(err, errInfo) {
		t.Fatal("non-Go input accepted")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("left an invalid inventory")
	}
}
