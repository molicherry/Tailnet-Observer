package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

func standaloneInfo() *debug.BuildInfo {
	const module = observer + "/" + pinned.Integration
	const tree = "../../build/test-android-core/tailscale"
	b := &debug.BuildInfo{GoVersion: pinned.OfficialGo, Main: debug.Module{Path: module, Version: "(devel)"}, Path: module + "/cmd/observer-android"}
	for _, s := range []string{"GOOS=android", "GOARCH=arm64", "CGO_ENABLED=1", "-buildmode=c-shared", "-tags=ts_omit_logtail,observer_full", "-trimpath=true"} {
		key, value, _ := strings.Cut(s, "=")
		b.Settings = append(b.Settings, debug.BuildSetting{Key: key, Value: value})
	}
	for _, m := range []struct{ ref, local string }{{observer + "@v0.0.0", "../.."}, {pinned.WindowsModule, tree}, {pinned.TransportModule, tree + "/observer-wireguard"}} {
		name, ver, _ := strings.Cut(m.ref, "@")
		b.Deps = append(b.Deps, &debug.Module{Path: name, Version: ver, Replace: &debug.Module{Path: m.local, Version: "(devel)"}})
	}
	b.Deps = append(b.Deps,
		&debug.Module{Path: "golang.org/x/crypto", Version: "v0.60.0", Sum: "h1:ZZMKc4TJTB73XU6H3cfAlI5bOWTnn47DUwAop52Vv/I="},
		&debug.Module{Path: "golang.org/x/net", Version: "v0.64.0", Sum: "h1:53ifrhEzp+ONK30skBCpjs0ucZyn/eIpWUhqQQjrFNM="},
	)
	return b
}

func TestStandaloneBuildEvidence(t *testing.T) {
	digest := [32]byte{42}
	b, err := inventory("libobserver.so", digest, standaloneInfo())
	if err != nil || bytes.Contains(b, []byte("test-android-core")) || bytes.Count(b, []byte("local-replacement")) != 3 {
		t.Fatal("unexpected local build evidence", err)
	}
	for name, edit := range map[string]func(*debug.BuildInfo){
		"kernel": func(i *debug.BuildInfo) { i.Deps[1].Version = "v1.0.0" },
		"other path": func(i *debug.BuildInfo) {
			i.Deps[2].Replace.Path = "../../build/elsewhere/tailscale/observer-wireguard"
		},
		"traversal": func(i *debug.BuildInfo) {
			for _, d := range i.Deps[1:3] {
				d.Replace.Path = strings.ReplaceAll(d.Replace.Path, "test-android-core", "..")
			}
		},
		"local sum":         func(i *debug.BuildInfo) { i.Deps[0].Sum = "untrusted" },
		"replacement chain": func(i *debug.BuildInfo) { i.Deps[0].Replace.Replace = &debug.Module{} },
		"unrecognized": func(i *debug.BuildInfo) {
			i.Deps = append(i.Deps, &debug.Module{Path: "example.invalid/unknown", Version: "v0.1.0", Replace: &debug.Module{Path: "../", Version: "(devel)"}})
		},
		"duplicate": func(i *debug.BuildInfo) { i.Deps = append(i.Deps, i.Deps[1]) },
		"missing":   func(i *debug.BuildInfo) { i.Deps = i.Deps[:2] },
		"embedded": func(i *debug.BuildInfo) {
			i.Deps = append(i.Deps, &debug.Module{Path: metaTS, Version: "v0.1.0", Sum: pinned.OfficialSum})
		},
		"entry":                  func(i *debug.BuildInfo) { i.Path = i.Main.Path + "/other" },
		"mixed compiler":         func(i *debug.BuildInfo) { i.GoVersion = "go1.27.4" },
		"network checksum":       func(i *debug.BuildInfo) { i.Deps[4].Sum = pinned.OfficialSum },
		"missing network module": func(i *debug.BuildInfo) { i.Deps = i.Deps[:4] },
		"compiler":               func(i *debug.BuildInfo) { i.GoVersion = "go1.0.1" },
		"arch":                   func(i *debug.BuildInfo) { i.Settings[1].Value = "amd64" },
		"tags":                   func(i *debug.BuildInfo) { i.Settings[4].Value = "observer_full" },
		"os":                     func(i *debug.BuildInfo) { i.Settings[0].Value = "linux"; i.Settings[2].Value = "0" },
		"trim":                   func(i *debug.BuildInfo) { i.Settings[5].Value = "false" },
	} {
		t.Run(name, func(t *testing.T) {
			i := standaloneInfo()
			edit(i)
			if _, err := inventory("libobserver.so", digest, i); !errors.Is(err, errInfo) {
				t.Fatal("accepted incorrect module evidence", err)
			}
		})
	}
}

func TestStandaloneNoticeCoverage(t *testing.T) {
	info := standaloneInfo()
	s := "Tailnet Observer Android Full dev-1\nGo runtime\nruntime terms\n"
	for _, d := range info.Deps {
		s += "----- " + d.Path + " / LICENSE.md -----\nterms\n"
	}
	s += "----- tailscale.com / PATENTS -----\nterms\n"
	if !checkFullNotices([]byte(s), info) || !checkFullNotices([]byte(strings.ReplaceAll(s, "\n", "\r\n")), info) {
		t.Fatal("notice coverage")
	}
	for _, bad := range []string{
		s + "\x00", s + "\xff", s + "----- tailscale.com / LICENSE.md -----\nagain\n",
		strings.Replace(s, "\nruntime terms\n", "\n \n", 1),
		strings.Replace(s, "LICENSE.md", "NOTICE", 1),
		strings.Replace(s, "LICENSE.md", "LICENSE/other", 1),
		strings.Replace(s, "LICENSE.md -----\nterms", "LICENSE.md -----\n ", 1),
		strings.Replace(s, "tailscale.com / LICENSE.md", "example.invalid / LICENSE", 1),
		strings.Replace(s, "Full dev-1", "Full", 1),
		strings.Replace(s, "Go runtime", "Nothing", 1),
	} {
		if checkFullNotices([]byte(bad), info) {
			t.Fatal("accepted incomplete section evidence")
		}
	}
}

func TestStandaloneAPKLayout(t *testing.T) {
	var clean []apkSample
	for _, n := range []string{"AndroidManifest.xml", "classes.dex", "resources.arsc", "res/drawable/observer.xml", "res/drawable/vpn.xml", fullAPKCore, fullAPKNotices} {
		clean = append(clean, apkSample{n, []byte{1}, 0600})
	}
	for _, alias := range []string{"", "OBSERVER", "ANDROIDD"} {
		items := append([]apkSample{}, clean...)
		if alias != "" {
			for _, s := range []string{"MANIFEST.MF", alias + ".SF", alias + ".RSA"} {
				items = append(items, apkSample{"META-INF/" + s, []byte{1}, 0600})
			}
		}
		if es, err := fullAPKEntries(t.Context(), apkTestZIP(t, items...)); err != nil || len(es) != len(items) {
			t.Fatal(alias, err)
		}
		if alias == "OBSERVER" {
			items[len(items)-1].name = "META-INF/ANDROIDD.RSA"
			if _, err := fullAPKEntries(t.Context(), apkTestZIP(t, items...)); err == nil {
				t.Fatal("mixed metadata")
			}
		}
	}
	for _, bad := range []apkSample{
		clean[0], {"classes2.dex", []byte{1}, 0600}, {"Assets/licenses.txt", []byte{1}, 0600},
		{"../licenses.txt", []byte{1}, 0600}, {fullAPKNotices, nil, 0600},
		{fullAPKNotices, []byte{1}, os.ModeSymlink | 0600}, {fullAPKNotices, make([]byte, (4<<20)+1), 0600},
	} {
		x := append([]apkSample{}, clean...)
		x[len(x)-1] = bad
		if _, err := fullAPKEntries(t.Context(), apkTestZIP(t, x...)); !errors.Is(err, errAPK) {
			t.Fatal("bad layout accepted", bad.name)
		}
	}
	z := apkTestZIP(t, clean...)
	if _, err := androidFullInventory(t.Context(), z); !errors.Is(err, errAPK) {
		t.Fatal("invalid ELF", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := androidFullInventory(ctx, z); !errors.Is(err, context.Canceled) {
		t.Fatal("ignores cancellation", err)
	}
	dex := make([]byte, 112)
	copy(dex, "dex\n038\x00")
	for off, v := range map[int]uint32{32: 112, 36: 112, 40: 0x12345678} {
		binary.LittleEndian.PutUint32(dex[off:], v)
	}
	if !fullAPKHeader("classes.dex", dex) || fullAPKHeader("classes.dex", dex[:111]) || apkCodeHeader("classes.dex", dex) {
		t.Fatal("distinct DEX format checks")
	}
}
