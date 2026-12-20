package main

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"debug/elf"
	_ "embed"
	"encoding/binary"
	"errors"
	"io/fs"
	"path"
	"strings"

	bom "github.com/molicherry/Tailnet-Observer/scripts/internal/cyclonedx"
)

var errAPK = errors.New("expected reviewed Android ARM64 package layout and component evidence")

// The approved list is part of the tool, never supplied by the inspected APK.
// Version files are evidence of declarations, not verified Maven coordinates.
//
//go:embed apk-versions.txt
var apkVersions string

const (
	flutterNotices    = "assets/flutter_assets/NOTICES.Z"
	unresolvedVersion = "META-INF/androidx.arch.core_core-runtime.version"
	androidXLicense   = "809fa1ed21450f59827d1e9aec720bbc4b687434fa22283c6cb5dd82a47ab9c0"
)

// The digests cover the original text, after decompressing the Flutter notice.
// The report separately records each file exactly as it occurs inside the ZIP.
var apkNotices = map[string]string{
	flutterNotices: "2ca85434b6c8ef557d409e3066f6229df11580881208ee2e4f657799cd7d7da0",
	"assets/flutter_assets/assets/images/services/LICENSE.md": "b1358dd06b375eb96df3dff0332c1e932fbd96882918de239bf2e50c179c0c5c",
	"META-INF/NOTICE.md": "992ed62dd3ee17d73ce6a4a5e02dd0fed9eb326bf386aa5304e6a512214df540",
	"META-INF/androidx/annotation/annotation/LICENSE.txt":            androidXLicense,
	"META-INF/androidx/lifecycle/lifecycle-common-java8/LICENSE.txt": androidXLicense,
	"META-INF/androidx/lifecycle/lifecycle-common/LICENSE.txt":       androidXLicense,
}

func apkLayout() (map[string]string, error) {
	parts := map[string]string{"classes.dex": "", "AndroidManifest.xml": "", "resources.arsc": ""}
	for _, lib := range []string{"libapp", "libbarhopper_v3", "libclash", "libdartjni", "libdatastore_shared_counter",
		"libflutter", "libimage_processing_util_jni", "librust_api", "libsqlite3", "libsurface_util_jni"} {
		parts["lib/arm64-v8a/"+lib+".so"] = ""
	}
	for name := range apkNotices {
		parts[name] = ""
	}
	for line := range strings.Lines(apkVersions) {
		name, version, ok := strings.Cut(strings.TrimSpace(line), " ")
		_, exists := parts[name]
		if !ok || exists || version == "" || (version == "unknown") != (name == unresolvedVersion) {
			return nil, errAPK
		}
		parts[name] = version
	}
	if len(parts) != 107 {
		return nil, errAPK
	}
	return parts, nil
}

func apkEntries(ctx context.Context, data []byte, layout map[string]string) (map[string]*zip.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) > 4096 {
		return nil, errAPK
	}
	entries := make(map[string]*zip.File, len(layout))
	seen := make(map[string]bool, len(z.File))
	var total uint64
	for _, f := range z.File {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n := f.Name
		if len(n) > 512 || !fs.ValidPath(n) || n == "." || strings.ContainsAny(n, "\\:\x00\r\n") || seen[n] ||
			!f.Mode().IsRegular() || f.Flags&1 != 0 || f.UncompressedSize64 > maxBinary ||
			(f.Method != zip.Store && f.Method != zip.Deflate) {
			return nil, errAPK
		}
		seen[n] = true
		total += f.UncompressedSize64
		if total > 256<<20 {
			return nil, errAPK
		}
		if _, required := layout[n]; required {
			entries[n] = f
			continue
		}
		// Other resources are bound by the APK hash only. Do not export
		// arbitrary names or silently omit new code or declaration files.
		lower := strings.ToLower(n)
		switch path.Ext(lower) {
		case ".dex", ".so", ".version", ".jar", ".aar", ".apk":
			return nil, errAPK
		case ".properties":
			if n != "META-INF/com/android/build/gradle/app-metadata.properties" {
				return nil, errAPK
			}
		}
		if strings.HasPrefix(lower, "lib/") || strings.Contains(lower, "license") ||
			strings.Contains(lower, "notice") || lower == "androidmanifest.xml" || lower == "resources.arsc" {
			return nil, errAPK
		}
	}
	if len(entries) != len(layout) {
		return nil, errAPK
	}
	return entries, nil
}

func apkVersionMatches(name, version string, b []byte) bool {
	switch {
	case name == unresolvedVersion:
		return version == "unknown" && string(b) == "task ':arch:core:core-runtime:writeVersionFile' property 'version'\n"
	case strings.HasSuffix(name, ".properties"):
		client := strings.TrimSuffix(name, ".properties")
		return string(b) == "version="+version+"\nclient="+client+"\n"+client+"_client="+version+"\n"
	case strings.HasPrefix(name, "META-INF/kotlinx_"):
		return string(b) == version
	default:
		return string(b) == version+"\n"
	}
}

func flutterDigest(ctx context.Context, data []byte) (string, error) {
	src, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return "", errAPK
	}
	b, readErr := bounded(ctx, src, 4<<20)
	closeErr := src.Close()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if readErr != nil || closeErr != nil || len(b) == 0 {
		return "", errAPK
	}
	return digestHex(b), nil
}

func apkCodeHeader(name string, data []byte) bool {
	u32 := binary.LittleEndian.Uint32
	switch name {
	case "classes.dex":
		return len(data) >= 112 && bytes.HasPrefix(data, []byte("dex\n037\x00")) &&
			u32(data[32:]) == uint32(len(data)) && u32(data[36:]) == 112 && u32(data[40:]) == 0x12345678
	case "AndroidManifest.xml":
		return len(data) >= 8 && u32(data) == 0x00080003 && u32(data[4:]) == uint32(len(data))
	case "resources.arsc":
		return len(data) >= 12 && u32(data) == 0x000c0002 && u32(data[4:]) == uint32(len(data))
	default:
		f, err := elf.NewFile(bytes.NewReader(data))
		return err == nil && f.Class == elf.ELFCLASS64 && f.Type == elf.ET_DYN &&
			f.Machine == elf.EM_AARCH64 && f.Data == elf.ELFDATA2LSB
	}
}

func apkFile(ctx context.Context, name, version string, entry *zip.File) (bom.Component, error) {
	limit := int64(maxBinary)
	notice, isNotice := apkNotices[name]
	if isNotice {
		limit = 1 << 20
	} else if version != "" {
		limit = 256
	}
	data, err := archiveMember(ctx, entry, limit)
	if err != nil {
		return bom.Component{}, err
	}
	sum := digestHex(data)
	c := bom.Component{Type: "file", Name: name, Hashes: []bom.Hash{{Algorithm: "SHA-256", Content: sum}}}
	switch {
	case version != "":
		if !apkVersionMatches(name, version, data) {
			return bom.Component{}, errAPK
		}
		c.Properties = []bom.Property{{Name: "observer:declared-version", Value: version}}
	case isNotice:
		if name == flutterNotices {
			sum, err = flutterDigest(ctx, data)
			if err != nil {
				return bom.Component{}, err
			}
			c.Properties = []bom.Property{{Name: "observer:uncompressed-sha256", Value: sum}}
		}
		if sum != notice {
			return bom.Component{}, errAPK
		}
	case !apkCodeHeader(name, data):
		return bom.Component{}, errAPK
	}
	return c, nil
}

// Keep the nested Go metadata on the library. In particular, the outer APK
// itself is not a Go program and may differ even when libclash.so is identical.
func apkInventory(ctx context.Context, data []byte) (*bom.Document, error) {
	layout, err := apkLayout()
	if err != nil {
		return nil, err
	}
	entries, err := apkEntries(ctx, data, layout)
	if err != nil {
		return nil, err
	}
	core, err := archiveMember(ctx, entries[apkCore], maxBinary)
	if err != nil {
		return nil, err
	}
	if !apkCodeHeader(apkCore, core) {
		return nil, errAPK
	}
	info, err := buildinfo.Read(bytes.NewReader(core))
	if err != nil {
		return nil, errInfo
	}
	goDoc, err := goInventory(path.Base(apkCore), sha256.Sum256(core), info)
	if err != nil {
		return nil, err
	}
	doc := bom.New("application", "FlClash Android ARM64", sha256.Sum256(data),
		bom.Property{Name: "observer:scope", Value: "Development APK, selected files, declared versions and Go core modules. No signature, provenance or complete license assurance."})
	library := goDoc.Metadata.Component
	library.Name = apkCore
	doc.Components = append(goDoc.Components, library)
	for name, version := range layout {
		if name == apkCore {
			continue
		}
		part, err := apkFile(ctx, name, version, entries[name])
		if err != nil {
			return nil, err
		}
		doc.Components = append(doc.Components, part)
	}
	return doc, ctx.Err()
}

func runAPK(ctx context.Context, source, dest, check string) error {
	data, err := regular(ctx, source, maxBinary)
	if err != nil {
		return err
	}
	doc, err := apkInventory(ctx, data)
	if err != nil {
		return err
	}
	raw, err := doc.Marshal()
	if err != nil {
		return err
	}
	return storeOrCompare(ctx, raw, dest, check)
}
