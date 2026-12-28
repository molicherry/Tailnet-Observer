package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/binary"
	"path"
	"regexp"
	"runtime/debug"
	"strings"
	"unicode/utf8"

	bom "github.com/molicherry/Tailnet-Observer/scripts/internal/cyclonedx"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

const (
	fullAPKCore    = "lib/arm64-v8a/libobserver.so"
	fullAPKNotices = "assets/licenses.txt"
)

var (
	fullStage      = regexp.MustCompile("^[A-Za-z0-9_-]{1,64}$")
	fullTitle      = regexp.MustCompile("^Tailnet Observer Android Full [A-Za-z0-9.+-]{1,64}$")
	fullNoticeFile = regexp.MustCompile("^(LICENSE|COPYING|LICENCE|NOTICE|PATENTS)([.-][A-Za-z0-9_.-]+)?$")
)

// These are logical, relative paths from stage-android-full. They must
// describe the same staging tree. Never open or emit these build paths.
func androidFullModules(info *debug.BuildInfo, settings map[string]string) (map[string]bool, error) {
	if !pinned.AndroidInventoryPins(info) || info.Main.Path != observer+"/"+pinned.Integration ||
		info.Path != info.Main.Path+"/cmd/observer-android" || settings["GOARCH"] != "arm64" ||
		settings["CGO_ENABLED"] != "1" || settings["-buildmode"] != "c-shared" ||
		settings["-tags"] != "ts_omit_logtail,observer_full" || settings["-trimpath"] != "true" {
		return nil, errInfo
	}
	core, _, _ := strings.Cut(pinned.WindowsModule, "@")
	transport, _, _ := strings.Cut(pinned.TransportModule, "@")
	required := map[string]string{observer: observer + "@v0.0.0", core: pinned.WindowsModule, transport: pinned.TransportModule}
	replacements := map[string]string{}
	for _, d := range info.Deps {
		if d == nil || strings.Contains(strings.ToLower(d.Path), "metacubex") || strings.Contains(strings.ToLower(d.Path), "flclash") {
			return nil, errInfo
		}
		want, ok := required[d.Path]
		if !ok {
			if d.Replace != nil {
				return nil, errInfo
			}
			continue
		}
		r := d.Replace
		if d.Path+"@"+d.Version != want || d.Sum != "" || r == nil || r.Version != "(devel)" ||
			r.Sum != "" || r.Replace != nil || r.Path == "" || replacements[d.Path] != "" {
			return nil, errInfo
		}
		replacements[d.Path] = r.Path
	}
	tree := replacements[core]
	stage := strings.TrimSuffix(strings.TrimPrefix(tree, "../../build/"), "/tailscale")
	if replacements[observer] != "../.." || !fullStage.MatchString(stage) || tree != "../../build/"+stage+"/tailscale" ||
		replacements[transport] != tree+"/observer-wireguard" {
		return nil, errInfo
	}
	return map[string]bool{observer: true, core: true, transport: true}, nil
}

// Only the two development signer aliases and the unsigned intermediate
// layout are supported. File names alone cannot establish signature validity.
func fullAPKEntries(ctx context.Context, data []byte) (map[string]*zip.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, errAPK
	}
	limits := map[string]uint64{
		fullAPKCore: 64 << 20, fullAPKNotices: 4 << 20, "classes.dex": 4 << 20,
		"AndroidManifest.xml": 1 << 20, "resources.arsc": 4 << 20,
		"res/drawable/observer.xml": 1 << 20, "res/drawable/vpn.xml": 1 << 20,
	}
	if len(z.File) == len(limits)+3 {
		alias := "OBSERVER"
		for _, f := range z.File {
			if f.Name == "META-INF/ANDROIDD.SF" {
				alias = "ANDROIDD"
			}
		}
		limits["META-INF/MANIFEST.MF"] = 64 << 10
		limits["META-INF/"+alias+".SF"] = 64 << 10
		limits["META-INF/"+alias+".RSA"] = 64 << 10
	}
	if len(z.File) != len(limits) {
		return nil, errAPK
	}
	entries := make(map[string]*zip.File, len(limits))
	for _, f := range z.File {
		if f.UncompressedSize64 == 0 || f.UncompressedSize64 > limits[f.Name] || entries[f.Name] != nil ||
			!f.Mode().IsRegular() || f.Flags&1 != 0 || (f.Method != zip.Store && f.Method != zip.Deflate) {
			return nil, errAPK
		}
		entries[f.Name] = f
	}
	return entries, ctx.Err()
}

// The builder emits the Go license, then one or more delimited files per
// module. Cross-check coverage, without treating headings as license IDs.
func checkFullNotices(data []byte, info *debug.BuildInfo) bool {
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return false
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	title, rest, ok := strings.Cut(text, "\nGo runtime\n")
	if !ok || !fullTitle.MatchString(title) {
		return false
	}
	runtimeText, rest, ok := strings.Cut(rest, "\n----- ")
	if !ok || strings.TrimSpace(runtimeText) == "" {
		return false
	}
	coverage := make(map[string]bool, len(info.Deps))
	for _, d := range info.Deps {
		coverage[d.Path] = false
	}
	seen := map[string]bool{}
	for block := range strings.SplitSeq(rest, "\n----- ") {
		label, body, ok := strings.Cut(block, " -----\n")
		if !ok || strings.TrimSpace(body) == "" || seen[label] {
			return false
		}
		seen[label] = true
		module, file, ok := strings.Cut(label, " / ")
		if !ok || !fullNoticeFile.MatchString(file) {
			return false
		}
		if _, known := coverage[module]; !known {
			return false
		}
		if strings.HasPrefix(file, "LICENSE") || strings.HasPrefix(file, "LICENCE") || strings.HasPrefix(file, "COPYING") {
			coverage[module] = true
		}
	}
	for _, ok := range coverage {
		if !ok {
			return false
		}
	}
	return len(coverage) > 0
}

func fullAPKHeader(name string, data []byte) bool {
	switch name {
	case "classes.dex":
		// D8 --min-api 26 generates DEX 038 for this application.
		u32 := binary.LittleEndian.Uint32
		return len(data) >= 112 && bytes.HasPrefix(data, []byte("dex\n038\x00")) &&
			u32(data[32:]) == uint32(len(data)) && u32(data[36:]) == 112 && u32(data[40:]) == 0x12345678
	case "res/drawable/observer.xml", "res/drawable/vpn.xml":
		return apkCodeHeader("AndroidManifest.xml", data)
	case "AndroidManifest.xml", "resources.arsc", fullAPKCore:
		return apkCodeHeader(name, data)
	}
	return strings.HasPrefix(name, "META-INF/")
}

func androidFullInventory(ctx context.Context, data []byte) (*bom.Document, error) {
	entries, err := fullAPKEntries(ctx, data)
	if err != nil {
		return nil, err
	}
	core, err := archiveMember(ctx, entries[fullAPKCore], 64<<20)
	if err != nil {
		return nil, err
	}
	if !fullAPKHeader(fullAPKCore, core) {
		return nil, errAPK
	}
	info, err := buildinfo.Read(bytes.NewReader(core))
	if err != nil {
		return nil, errInfo
	}
	goDoc, err := goInventory(path.Base(fullAPKCore), sha256.Sum256(core), info)
	if err != nil {
		return nil, err
	}
	doc := bom.New("application", "Tailnet Observer Android Full ARM64", sha256.Sum256(data),
		bom.Property{Name: "observer:scope", Value: "Development APK files, Go module declarations and license section coverage. Signature, provenance and license compliance require separate verification."})
	lib := goDoc.Metadata.Component
	lib.Name = fullAPKCore
	doc.Components = append(goDoc.Components, lib)
	for name, entry := range entries {
		if name == fullAPKCore {
			continue
		}
		b, err := archiveMember(ctx, entry, 4<<20)
		if err != nil {
			return nil, err
		}
		if name == fullAPKNotices {
			if !checkFullNotices(b, info) {
				return nil, errAPK
			}
		} else if !fullAPKHeader(name, b) {
			return nil, errAPK
		}
		doc.Components = append(doc.Components, bom.Component{Type: "file", Name: name, Hashes: []bom.Hash{{Algorithm: "SHA-256", Content: digestHex(b)}}})
	}
	return doc, ctx.Err()
}

func runAndroidFull(ctx context.Context, source, dest, check string) error {
	data, err := regular(ctx, source, maxBinary)
	if err != nil {
		return err
	}
	doc, err := androidFullInventory(ctx, data)
	if err != nil {
		return err
	}
	raw, err := doc.Marshal()
	if err != nil {
		return err
	}
	return storeOrCompare(ctx, raw, dest, check)
}
