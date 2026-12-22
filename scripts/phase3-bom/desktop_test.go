package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
)

// Independent names: removing an entry from the review list must not also
// remove it from the regression input. All notice bodies here are synthetic.
func desktopFixture(t *testing.T) ([]byte, []byte) {
	t.Helper()
	var ns strings.Builder
	ns.WriteString(noticeHeader)
	pkgs := map[string]any{"node_modules/only-for-tests": map[string]any{"dev": true, "location": "local-placeholder"}}
	for _, name := range []string{"@lucide/vue", "@vue/runtime-core", "@vue/runtime-dom", "@vue/reactivity", "@vue/shared"} {
		license := "MIT"
		if name == "@lucide/vue" {
			license = "ISC"
		}
		fmt.Fprintf(&ns, "\n## %s - 1.2.3 (%s)\n\n", name, license)
		if license == "ISC" {
			ns.WriteString("ISC License\nPermission to use\nFeather\n")
		}
		fmt.Fprintf(&ns, "The MIT License (MIT)\nCopyright test %s\nPermission is hereby granted\n", name)
		h := sha512.Sum512([]byte(name))
		pkgs["node_modules/"+name] = map[string]any{
			"version": "1.2.3", "license": license,
			"resolved":  "https://registry.npmjs.org/" + name + "/-/" + path.Base(name) + "-1.2.3.tgz",
			"integrity": "sha512-" + base64.StdEncoding.EncodeToString(h[:]),
		}
	}
	lock, err := json.Marshal(map[string]any{"name": "observer-desktop", "lockfileVersion": 3, "packages": pkgs})
	if err != nil {
		t.Fatal(err)
	}
	return []byte(ns.String()), lock
}

func windowsInfo(arch string) *debug.BuildInfo {
	i := sampleInfo()
	i.Main.Path, i.Path = desktopModule, desktopModule
	i.Settings = []debug.BuildSetting{
		{Key: "GOOS", Value: "windows"}, {Key: "GOARCH", Value: arch}, {Key: "CGO_ENABLED", Value: "0"},
		{Key: "-tags", Value: "desktop,production,ts_omit_logtail"}, {Key: "-buildmode", Value: "exe"}, {Key: "-trimpath", Value: "true"},
	}
	return i
}

func TestDesktopInventory(t *testing.T) {
	notice, lock := desktopFixture(t)
	pathDir := t.TempDir()
	lockPath := filepath.Join(pathDir, "package-lock.json")
	src := filepath.Join(pathDir, desktopName)
	if err := os.WriteFile(lockPath, lock, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pathDir, desktopNotices), notice, 0600); err != nil {
		t.Fatal(err)
	}
	exe := append([]byte("payload:"), notice...)
	sum := sha256.Sum256(exe)
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			i := windowsInfo(arch)
			build := func() []byte {
				d, err := goInventory(desktopName, sum, i)
				if err != nil {
					t.Fatal(err)
				}
				if err := addDesktop(t.Context(), src, lockPath, exe, i, d); err != nil {
					t.Fatal(err)
				}
				if len(d.Components) != len(i.Deps)+5 || d.Compositions[0].Aggregate != "incomplete" {
					t.Fatal("coverage")
				}
				for _, c := range d.Components[len(i.Deps):] {
					if len(c.Hashes) != 0 || c.Version != "1.2.3" || len(c.Properties) != 3 || !strings.HasPrefix(c.Properties[0].Value, "sha512-") {
						t.Fatal("package archive misrepresented")
					}
				}
				data, err := d.Marshal()
				if err != nil {
					t.Fatal(err)
				}
				return data
			}
			first := build()
			if !bytes.Equal(first, build()) {
				t.Fatal("unstable inventory")
			}
			for _, v := range []string{digestHex(lock), digestHex(notice), digestHex(exe), "@lucide/vue", "@vue/reactivity", "npm:declared-license"} {
				if !bytes.Contains(first, []byte(v)) {
					t.Fatalf("missing field %s", v)
				}
			}
			for _, v := range []string{"local-placeholder", "registry.npmjs.org", "only-for-tests", "node_modules", pathDir, "Go build metadata only"} {
				if bytes.Contains(first, []byte(v)) {
					t.Fatal("unrelated item or location retained")
				}
			}
		})
	}
	i := windowsInfo("amd64")
	d, err := goInventory(desktopName, sum, i)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		binary []byte
		change func(*debug.BuildInfo)
	}{
		{"absent", []byte("no notice"), nil},
		{"duplicate", bytes.Repeat(notice, 2), nil},
		{"module", exe, func(i *debug.BuildInfo) { i.Main.Path = observer }},
		{"package", exe, func(i *debug.BuildInfo) { i.Path = observer }},
		{"target", exe, func(i *debug.BuildInfo) { i.Settings[0].Value = "linux" }},
		{"tags", exe, func(i *debug.BuildInfo) { i.Settings[3].Value = "desktop" }},
		{"trim", exe, func(i *debug.BuildInfo) { i.Settings[5].Value = "false" }},
		{"mode", exe, func(i *debug.BuildInfo) { i.Settings[4].Value = "plugin" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			info := windowsInfo("amd64")
			if test.change != nil {
				test.change(info)
			}
			if err := addDesktop(t.Context(), src, lockPath, test.binary, info, d); !errors.Is(err, errDesktop) {
				t.Fatal("unexpected match")
			}
		})
	}
	if len(d.Components) != len(i.Deps) {
		t.Fatal("failed test changed document")
	}
	for _, in := range []struct{ file, member string }{{"other.exe", ""}, {src, "bin/tailscale"}} {
		if err := run(t.Context(), in.file, in.member, "new", "", frontendEvidence{desktopLock: lockPath}); !errors.Is(err, errInput) {
			t.Fatal("wrong inputs reached file lookup")
		}
	}
}

func TestDesktopEvidenceRejected(t *testing.T) {
	notice, lock := desktopFixture(t)
	if p, err := desktopComponents(t.Context(), bytes.ReplaceAll(notice, []byte("\n"), []byte("\r\n")), lock); err != nil || len(p) != 5 {
		t.Fatal("CRLF")
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if _, err := desktopComponents(ctx, notice, lock); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation")
	}
	for _, bad := range [][]byte{[]byte("[]"), []byte("{"), []byte("{\"x\":}"), append(bytes.Clone(lock), 'x'), {0xff}} {
		if _, err := desktopComponents(t.Context(), notice, bad); !errors.Is(err, errDesktop) {
			t.Fatal("invalid lock accepted")
		}
	}
	for _, test := range []struct {
		name     string
		inLock   bool
		from, to string
	}{
		{"duplicate-key", true, `"lockfileVersion":3`, `"lockfileVersion":3,"lockfile\u0056ersion":3`},
		{"duplicate-record", true, `"node_modules/@lucide/vue":`, `"node_modules/@lucide/vue":{},"node_modules/@lucide/vue":`},
		{"duplicate-license", true, `"license":"ISC"`, `"license":"MIT","license":"ISC"`},
		{"root", true, "observer-desktop", "other-project"},
		{"schema", true, `"lockfileVersion":3`, `"lockfileVersion":2`},
		{"missing", true, "node_modules/@vue/shared", "node_modules/not-the-same"},
		{"ambiguous", true, `"packages":{`, `"packages":{"node_modules/other/node_modules/@vue/reactivity":{},`},
		{"name", true, `"license":"ISC"`, `"name":"alias","license":"ISC"`},
		{"version", true, `"version":"1.2.3"`, `"version":"1.2.4"`},
		{"non-string", true, `"license":"ISC"`, `"license":7`},
		{"origin", true, "registry.npmjs.org", "example.invalid"},
		{"source", true, "vue-1.2.3.tgz", "other-1.2.3.tgz"},
		{"integrity", true, "sha512-", "sha256-"},
		{"integrity-length", true, "sha512-", "sha512-AAAA"},
		{"dev-tool", true, `"license":"ISC"`, `"dev":true,"license":"ISC"`},
		{"link", true, `"license":"ISC"`, `"link":true,"license":"ISC"`},
		{"optional", true, `"license":"ISC"`, `"optional":true,"license":"ISC"`},
		{"notice-count", false, "## @vue/shared", "@vue/shared"},
		{"missing-notice", false, "Copyright", "..."},
		{"missing-other-terms", false, "Feather", "..."},
		{"heading", false, "# Licenses", "# Generated"},
		{"repeated-package", false, "## @vue/shared", "## @vue/reactivity"},
		{"unknown-package", false, "## @vue/shared", "## @vue/not-shipped"},
		{"unicode", false, "@vue/shared", "@vue/共享"},
		{"truncated", false, "Permission is hereby granted", "short"},
		{"null", false, "Copyright", "Copy\x00right"},
	} {
		t.Run(test.name, func(t *testing.T) {
			n, l := notice, lock
			b := &n
			if test.inLock {
				b = &l
			}
			if !bytes.Contains(*b, []byte(test.from)) {
				t.Fatal("invalid mutation")
			}
			*b = bytes.Replace(*b, []byte(test.from), []byte(test.to), 1)
			if p, err := desktopComponents(t.Context(), n, l); !errors.Is(err, errDesktop) || len(p) != 0 {
				t.Fatal("bad evidence or partial output accepted")
			}
		})
	}
}
