// Command phase3-bom inventories one development binary without executing
// it. The optional Windows desktop check also binds Vite notices to npm
// lock entries. These development inventories are deliberately incomplete.
package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"

	bom "github.com/molicherry/Tailnet-Observer/scripts/internal/cyclonedx"
)

const maxBinary = 128 << 20

var (
	errInput    = errors.New("expected one supported regular development binary")
	errInfo     = errors.New("missing or inconsistent Go build metadata")
	errMismatch = errors.New("inventory differs from the binary")
)

func main() {
	source := flag.String("in", "", "Go binary, Full Linux ZIP or Android development AAR/APK")
	member := flag.String("member", "", "one supported Linux program or Android ARM64 core entry")
	lock := flag.String("desktop-lock", "", "cross-check bundled desktop notices against this package-lock.json")
	dest := flag.String("out", "", "new CycloneDX JSON file")
	check := flag.String("check", "", "verify an existing inventory against this program")
	flag.Parse()
	if *source == "" || (*lock != "" && *member != "") || (*dest == "") == (*check == "") || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, *source, *member, *dest, *check, *lock)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Go inventory:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, source, member, dest, check, lock string) error {
	if lock != "" && (member != "" || filepath.Base(source) != desktopName) {
		return errInput
	}
	data, err := program(ctx, source, member)
	if err != nil {
		return err
	}
	info, err := buildinfo.Read(bytes.NewReader(data))
	if err != nil {
		return errInfo
	}
	name := filepath.Base(source)
	if member != "" {
		name = filepath.Base(member)
	}
	doc, err := goInventory(name, sha256.Sum256(data), info)
	if err != nil {
		return err
	}
	if lock != "" {
		if err := addDesktop(ctx, source, lock, data, info, doc); err != nil {
			return err
		}
	}
	raw, err := doc.Marshal()
	if err != nil {
		return err
	}
	return storeOrCompare(ctx, raw, dest, check)
}

func storeOrCompare(ctx context.Context, raw []byte, dest, check string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if (dest == "") == (check == "") || len(raw) == 0 || len(raw) > 4<<20 {
		return errInput
	}
	if check != "" {
		b, err := regular(ctx, check, 4<<20)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || !bytes.Equal(b, raw) {
			return errMismatch
		}
		return nil
	}
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errors.New("cannot create new inventory")
	}
	n, writeErr := out.Write(raw)
	closeErr := out.Close()
	if writeErr != nil || closeErr != nil || n != len(raw) {
		return errors.New("inventory write incomplete")
	}
	return nil
}

func program(ctx context.Context, source, member string) ([]byte, error) {
	data, err := regular(ctx, source, maxBinary)
	if err != nil || member == "" {
		return data, err
	}
	switch member {
	case "bin/tailscale", "bin/tailscaled", "bin/observer-agent-full", "bin/observer-migrate", aarCore, apkCore:
	default:
		return nil, errInput
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, errInput
	}
	var entry *zip.File
	for _, f := range z.File {
		if f.Name == member {
			if entry != nil || !f.Mode().IsRegular() || f.UncompressedSize64 == 0 || f.UncompressedSize64 > maxBinary {
				return nil, errInput
			}
			entry = f
		}
	}
	if entry == nil {
		return nil, errInput
	}
	f, err := entry.Open()
	if err != nil {
		return nil, errInput
	}
	b, err := bounded(ctx, f, maxBinary)
	closeErr := f.Close()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || closeErr != nil || uint64(len(b)) != entry.UncompressedSize64 {
		return nil, errInput
	}
	return b, nil
}

func regular(ctx context.Context, path string, limit int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > limit {
		return nil, errInput
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errInput
	}
	data, readErr := bounded(ctx, f, limit)
	after, statErr := f.Stat()
	closeErr := f.Close()
	if readErr != nil {
		return nil, readErr
	}
	if statErr != nil || closeErr != nil || !os.SameFile(st, after) || st.Size() != after.Size() || int64(len(data)) != after.Size() || !after.ModTime().Equal(st.ModTime()) {
		return nil, errInput
	}
	return data, nil
}

func bounded(ctx context.Context, r io.Reader, limit int64) ([]byte, error) {
	var b bytes.Buffer
	buf := make([]byte, 64<<10)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := r.Read(buf)
		if int64(b.Len()+n) > limit {
			return nil, errInput
		}
		b.Write(buf[:n])
		if err == io.EOF {
			return b.Bytes(), nil
		}
		if err != nil || n == 0 {
			return nil, errInput
		}
	}
}

var (
	modulePath = regexp.MustCompile("^[a-zA-Z0-9_~-][a-zA-Z0-9_~.+-]*(/[a-zA-Z0-9_~+.-]+)*$")
	version    = regexp.MustCompile("^v[0-9]+[.][0-9]+[.][0-9]+([+-][A-Za-z0-9.+-]+)?$")
	goVersion  = regexp.MustCompile("^go[0-9]+[.][0-9]+[.][0-9]+$")
)

func validModule(name string) bool {
	return modulePath.MatchString(name) && !strings.Contains(name, "/../") && !strings.Contains(name, "/./") && !strings.HasSuffix(name, "/..") && !strings.HasSuffix(name, "/.")
}

func dependency(d *debug.Module, mobile map[string]bool) (bom.Component, error) {
	if d == nil || !validModule(d.Path) || !version.MatchString(d.Version) {
		return bom.Component{}, errInfo
	}
	entry := bom.Component{Type: "library", Name: d.Path}
	if rep := d.Replace; rep != nil {
		if rep.Replace != nil {
			return bom.Component{}, errInfo
		}
		entry.Properties = []bom.Property{{Name: "go:requested-module", Value: d.Path}, {Name: "go:requested-version", Value: d.Version}}
		if rep.Version == "(devel)" || rep.Version == "" {
			// Only the declared local substitutions are expected. Never
			// serialize a private build path as the replacement name.
			ok := mobile[d.Path]
			if mobile == nil {
				ok = d.Path == observer && (rep.Path == ".." || rep.Path == "../.." || rep.Path == "../../..") ||
					d.Path == metaTS && rep.Path == "../metacubex-tailscale"
			}
			if !ok || rep.Sum != "" {
				return bom.Component{}, errInfo
			}
			entry.Properties = append(entry.Properties, bom.Property{Name: "go:source", Value: "local-replacement"})
			return entry, nil
		}
		d = rep
	}
	if !validModule(d.Path) || !version.MatchString(d.Version) || !strings.HasPrefix(d.Sum, "h1:") {
		return bom.Component{}, errInfo
	}
	sum, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(d.Sum, "h1:"))
	if err != nil || len(sum) != 32 || "h1:"+base64.StdEncoding.EncodeToString(sum) != d.Sum {
		return bom.Component{}, errInfo
	}
	entry.Name, entry.Version = d.Path, d.Version
	// h1 covers the module tree and is not a hash of the binary or ZIP.
	entry.Properties = append(entry.Properties, bom.Property{Name: "go:module-sum", Value: d.Sum})
	return entry, nil
}

func goInventory(name string, digest [32]byte, info *debug.BuildInfo) (*bom.Document, error) {
	if info == nil || !validModule(name) || strings.Contains(name, "/") || !goVersion.MatchString(info.GoVersion) || !validModule(info.Main.Path) ||
		!validModule(info.Path) || (info.Path != info.Main.Path && !strings.HasPrefix(info.Path, info.Main.Path+"/")) ||
		info.Main.Version != "(devel)" || info.Main.Replace != nil || len(info.Deps) == 0 {
		return nil, errInfo
	}
	values := map[string]string{}
	for _, s := range info.Settings {
		switch s.Key {
		case "GOOS", "GOARCH", "CGO_ENABLED", "-buildmode", "-tags", "-trimpath":
			if _, ok := values[s.Key]; ok {
				return nil, errInfo
			}
			values[s.Key] = s.Value
		}
	}
	kind := "application"
	var mobile map[string]bool
	if values["GOOS"] == "android" {
		var err error
		mobile, err = androidModules(name, info, values)
		if err != nil {
			return nil, err
		}
		kind = "library"
	} else if name == filepath.Base(aarCore) || name == filepath.Base(apkCore) ||
		(values["GOOS"] != "linux" && values["GOOS"] != "windows") ||
		(values["GOARCH"] != "amd64" && values["GOARCH"] != "arm64") || values["CGO_ENABLED"] != "0" {
		return nil, errInfo
	}
	doc := bom.New(kind, name, digest,
		bom.Property{Name: "observer:scope", Value: "Go build metadata only. No assurance of complete licenses, non-Go assets, source provenance or signatures."},
		bom.Property{Name: "go:main", Value: info.Main.Path}, bom.Property{Name: "go:package", Value: info.Path},
		bom.Property{Name: "go:toolchain", Value: info.GoVersion}, bom.Property{Name: "go:os", Value: values["GOOS"]},
		bom.Property{Name: "go:arch", Value: values["GOARCH"]}, bom.Property{Name: "go:cgo", Value: values["CGO_ENABLED"]},
	)
	seen := map[string]bool{}
	for _, d := range info.Deps {
		c, err := dependency(d, mobile)
		if err != nil || seen[d.Path] {
			return nil, errInfo
		}
		seen[d.Path] = true
		doc.Components = append(doc.Components, c)
	}
	return doc, nil
}
