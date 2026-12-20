package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"debug/elf"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func dashboardFixture(t *testing.T) ([]byte, []byte, []byte) {
	t.Helper()
	licenses, desktop := desktopFixture(t)
	var lock struct {
		Name     string         `json:"name"`
		Version  int            `json:"lockfileVersion"`
		Packages map[string]any `json:"packages"`
	}
	if err := json.Unmarshal(desktop, &lock); err != nil {
		t.Fatal(err)
	}
	lock.Name = "web"
	for _, item := range []struct{ name, license, body string }{
		{"echarts", "Apache-2.0", "Apache License\nVersion 2.0, January 2004\nEND OF TERMS AND CONDITIONS\nWITHOUT WARRANTIES OR CONDITIONS"},
		{"tslib", "0BSD", "Copyright (c) Microsoft Corporation. Permission to use, copy, modify, and/or distribute. DISCLAIMS ALL WARRANTIES"},
		{"zrender", "BSD-3-Clause", "BSD 3-Clause License Baidu Inc. Redistributions of source code IN NO EVENT SHALL THE COPYRIGHT HOLDER"},
	} {
		licenses = fmt.Appendf(licenses, "\n## %s - 1.2.3 (%s)\n\n%s\n", item.name, item.license, item.body)
		h := sha512.Sum512([]byte(item.name))
		lock.Packages["node_modules/"+item.name] = map[string]string{
			"version": "1.2.3", "license": item.license,
			"resolved":  "https://registry.npmjs.org/" + item.name + "/-/" + item.name + "-1.2.3.tgz",
			"integrity": "sha512-" + base64.StdEncoding.EncodeToString(h[:]),
		}
	}
	locked, err := json.Marshal(lock)
	if err != nil {
		t.Fatal(err)
	}
	notices := []byte("Apache ECharts\nThe Apache Software Foundation\nCopyright 2010-2016 Mike Bostock\nRedistributions in binary form\nIN NO EVENT SHALL THE COPYRIGHT OWNER OR CONTRIBUTORS")
	return licenses, notices, locked
}

func TestDashboardComponents(t *testing.T) {
	licenses, notices, locked := dashboardFixture(t)
	c, err := dashboardComponents(t.Context(), licenses, notices, locked)
	if err != nil || len(c) != 8 {
		t.Fatal("expected eight bundled packages", err)
	}
	if _, err := desktopComponents(t.Context(), licenses, locked); !errors.Is(err, errDesktop) {
		t.Fatal("dashboard passed as desktop")
	}
	for _, test := range []struct {
		name     string
		index    int
		from, to string
	}{
		{"missing-apache", 0, "END OF TERMS AND CONDITIONS", "missing"},
		{"missing-0bsd", 0, "DISCLAIMS ALL WARRANTIES", "missing"},
		{"missing-zrender", 0, "Baidu Inc.", "missing"},
		{"duplicate-vue", 0, "tslib - 1.2.3 (0BSD)", "@vue/shared - 1.2.3 (MIT)"},
		{"no-feather", 0, "Feather", "missing"},
		{"no-echarts", 1, "Apache ECharts", "missing"},
		{"no-d3", 1, "Mike Bostock", "missing"},
		{"notice-nul", 1, "form", "form\x00"},
		{"wrong-lock", 2, "\"web\"", "\"observer-desktop\""},
		{"duplicate", 2, `"node_modules/echarts":`, `"node_modules/echarts":{},"node_modules/echarts":`},
		{"version", 2, "tslib-1.2.3.tgz", "tslib-1.2.4.tgz"},
		{"license", 2, "BSD-3-Clause", "MIT"},
		{"dev", 2, `"node_modules/zrender":{`, `"node_modules/zrender":{"dev":true,`},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := [][]byte{licenses, notices, locked}
			raw := args[test.index]
			if !bytes.Contains(raw, []byte(test.from)) {
				t.Fatal("missing mutation target")
			}
			args[test.index] = bytes.Replace(raw, []byte(test.from), []byte(test.to), 1)
			got, err := dashboardComponents(t.Context(), args[0], args[1], args[2])
			if !errors.Is(err, errDashboard) || len(got) != 0 {
				t.Fatal("accepted mismatched dashboard")
			}
		})
	}
}

func testWebFiles() map[string][]byte {
	return map[string][]byte{
		"dist/": nil, "dist/assets/": nil,
		"dist/index.html": []byte("index"), "dist/observer.svg": []byte("image"),
		"dist/licenses.txt": []byte("primary"), "dist/notices.txt": []byte("others"),
		"dist/assets/index-a1234567.js":     []byte("application"),
		"dist/assets/PathChart-b1234567.js": []byte("charts"),
		"dist/assets/style-c1234567.css":    []byte("sheet"),
	}
}

func testWebSection(base uint64, files map[string][]byte) []byte {
	body := make([]byte, 24+len(files)*48)
	put := binary.LittleEndian.PutUint64
	put(body, base+24)
	put(body[8:], uint64(len(files)))
	put(body[16:], uint64(len(files)))
	for i, n := range slices.Sorted(maps.Keys(files)) {
		off := 24 + 48*i
		for _, b := range [][]byte{[]byte(n), files[n]} {
			if len(b) != 0 {
				put(body[off:], base+uint64(len(body)))
				put(body[off+8:], uint64(len(b)))
				body = append(body, b...)
			}
			off += 16
		}
	}
	return body
}

func TestDashboardEmbed(t *testing.T) {
	const base = 0x12000
	want := testWebFiles()
	body := testWebSection(base, want)
	if err := matchDashboardFS(t.Context(), body, base, want); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		offset int
		word   uint64
	}{
		{"wrong-table-pointer", 0, base + 48}, {"count", 8, 8}, {"capacity", 16, 10},
		{"name-pointer", 24, 0}, {"name-length", 32, math.MaxUint64}, {"invalid-directory", 40, base},
		{"content-pointer", 24 + 48*2 + 16, base - 1}, {"content-length", 24 + 48*2 + 24, math.MaxUint64},
	} {
		t.Run(test.name, func(t *testing.T) {
			b := bytes.Clone(body)
			binary.LittleEndian.PutUint64(b[test.offset:], test.word)
			if !errors.Is(matchDashboardFS(t.Context(), b, base, want), errDashboard) {
				t.Fatal("invalid file record accepted")
			}
		})
	}
	for _, n := range []int{0, 7, 20, 35, len(body) - 1} {
		if !errors.Is(matchDashboardFS(t.Context(), body[:n], base, want), errDashboard) {
			t.Fatal("short section accepted", n)
		}
	}
	twice := append(bytes.Clone(body), testWebSection(base+uint64(len(body)), want)...)
	if !errors.Is(matchDashboardFS(t.Context(), twice, base, want), errDashboard) {
		t.Fatal("duplicate file table accepted")
	}
	if !errors.Is(matchDashboardFS(t.Context(), body, math.MaxUint64, want), errDashboard) {
		t.Fatal("address overflow")
	}
	swapped := maps.Clone(want)
	x, y := "dist/index.html", "dist/observer.svg"
	swapped[x], swapped[y] = want[y], want[x]
	truncated := maps.Clone(want)
	truncated[x] = want[x][:3]
	for _, other := range []map[string][]byte{swapped, truncated} {
		if !errors.Is(matchDashboardFS(t.Context(), body, base, other), errDashboard) {
			t.Fatal("unrelated or partial bytes accepted")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(matchDashboardFS(ctx, body, base, want), context.Canceled) {
		t.Fatal("ignored cancellation")
	}
	if !errors.Is(checkDashboardFS(t.Context(), body, "amd64", want), errDashboard) {
		t.Fatal("non-ELF bytes accepted")
	}
}

func TestDashboardLayout(t *testing.T) {
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "dist", "assets"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, b := range testWebFiles() {
		if b != nil {
			if err := os.WriteFile(filepath.Join(base, name), b, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	})
	if files, err := dashboardFiles(root); err != nil || len(files) != 7 {
		t.Fatal(files, err)
	}
	extra := "dist/assets/source.js.map"
	if err := os.WriteFile(filepath.Join(base, extra), []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := dashboardFiles(root); !errors.Is(err, errDashboard) {
		t.Fatal("unreviewed asset accepted")
	}
	if err := root.Remove(extra); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(base, "dist/assets/style-c1234567.css"), filepath.Join(base, "dist/assets/index-aaaaaaaa.js")); err != nil {
		t.Fatal(err)
	}
	if _, err := dashboardFiles(root); !errors.Is(err, errDashboard) {
		t.Fatal("two entry scripts, no CSS")
	}
	for _, e := range []frontendEvidence{{webRoot: base}, {webRoot: base, desktopLock: "lock"}} {
		if e.supports(desktopName, "") || e.supports(serverName, "bin/tailscale") || e.supports(serverName, "") != (e.desktopLock == "") {
			t.Fatal("frontend flags")
		}
	}
}

// Minimal little-endian ELF metadata for a data-only fixture. It contains no
// program headers, machine code or entry point and is never executed.
func dashboardELF(t *testing.T, arch string, files map[string][]byte) []byte {
	t.Helper()
	const addr = 0x30000
	section := testWebSection(addr, files)
	names := []byte("\x00.shstrtab\x00.rodata\x00")
	h := elf.Header64{Type: uint16(elf.ET_EXEC), Machine: uint16(elf.EM_X86_64), Version: 1,
		Ehsize: 64, Shoff: 64, Shentsize: 64, Shnum: 3, Shstrndx: 1}
	if arch == "arm64" {
		h.Machine = uint16(elf.EM_AARCH64)
	}
	copy(h.Ident[:], "\x7fELF\x02\x01\x01")
	var buf bytes.Buffer
	for _, v := range []any{h, elf.Section64{},
		elf.Section64{Name: 1, Type: uint32(elf.SHT_STRTAB), Off: 256, Size: uint64(len(names))},
		elf.Section64{Name: 11, Type: uint32(elf.SHT_PROGBITS), Flags: uint64(elf.SHF_ALLOC), Addr: addr, Off: 256 + uint64(len(names)), Size: uint64(len(section))},
	} {
		if err := binary.Write(&buf, binary.LittleEndian, v); err != nil {
			t.Fatal(err)
		}
	}
	buf.Write(names)
	buf.Write(section)
	return buf.Bytes()
}

func TestDashboardInventory(t *testing.T) {
	dir := t.TempDir()
	files := testWebFiles()
	licenses, notices, lock := dashboardFixture(t)
	files["dist/licenses.txt"], files["dist/notices.txt"] = licenses, notices
	if err := os.MkdirAll(filepath.Join(dir, "dist", "assets"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name string, b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range files {
		if body != nil {
			write(name, body)
		}
	}
	write("package-lock.json", lock)
	for _, arch := range []string{"amd64", "arm64"} {
		info := windowsInfo(arch)
		info.Main.Path, info.Path = serverModule, serverModule
		for i, s := range info.Settings {
			switch s.Key {
			case "GOOS":
				info.Settings[i].Value = "linux"
			case "-tags":
				info.Settings[i].Value = "ts_omit_logtail,observer_web"
			}
		}
		bin := dashboardELF(t, arch, files)
		check := func(payload []byte) ([]byte, error) {
			t.Helper()
			doc, err := goInventory(serverName, sha256.Sum256(payload), info)
			if err != nil {
				t.Fatal(err)
			}
			before := len(doc.Components)
			if err := addDashboard(t.Context(), dir, payload, info, doc); err != nil {
				if len(doc.Components) != before {
					t.Fatal("partial file evidence on failure")
				}
				return nil, err
			}
			if len(doc.Components) != before+7+8 {
				t.Fatal("incomplete component list")
			}
			return doc.Marshal()
		}
		a, err := check(bin)
		if err != nil {
			t.Fatal(err)
		}
		b, err := check(bin)
		if err != nil || !bytes.Equal(a, b) {
			t.Fatal("nondeterministic output", err)
		}
		for _, s := range []string{digestHex(lock), digestHex(notices), "npm:integrity", "incomplete"} {
			if !bytes.Contains(a, []byte(s)) {
				t.Fatalf("missing evidence %s", s)
			}
		}
		for _, s := range []string{dir, "registry.npmjs.org", "only-for-tests", "node_modules", "Go build metadata only"} {
			if bytes.Contains(a, []byte(s)) {
				t.Fatal("unexpected disclosure")
			}
		}
		for _, name := range []string{"dist/licenses.txt", "dist/notices.txt", "dist/assets/PathChart-b1234567.js"} {
			write(name, files[name][:len(files[name])-1])
			if _, err := check(bin); !errors.Is(err, errDashboard) {
				t.Fatalf("short asset %s accepted: %v", name, err)
			}
			write(name, files[name])
		}
		if _, err := check(dashboardELF(t, map[string]string{"amd64": "arm64", "arm64": "amd64"}[arch], files)); !errors.Is(err, errDashboard) {
			t.Fatal("wrong machine")
		}
		write("package-lock.json", []byte("{}"))
		if _, err := check(bin); !errors.Is(err, errDashboard) {
			t.Fatal("unrelated lock accepted")
		}
		write("package-lock.json", lock)
		info.Path += "/unrelated"
		if _, err := check(bin); !errors.Is(err, errDashboard) {
			t.Fatal("other program accepted")
		}
	}
}
