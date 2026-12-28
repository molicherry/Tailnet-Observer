// Command phase3-bom inventories one development artifact without executing
// it. The optional frontend checks bind Vite notices to npm lock entries.
// These development inventories are deliberately incomplete.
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
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

const maxBinary = 128 << 20

var (
	errInput    = errors.New("expected one supported regular development binary")
	errInfo     = errors.New("missing or inconsistent Go build metadata")
	errMismatch = errors.New("inventory differs from the binary")
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := command(ctx, os.Args[1:], os.Stderr)
	stop()
	os.Exit(code)
}

func command(ctx context.Context, args []string, diag io.Writer) int {
	// The default flag diagnostics echo arguments and the executable path.
	fs := flag.NewFlagSet("phase3-bom", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var source, apk, androidFull, member, dest, check string
	var evidence buildEvidence
	setOnce := func(dst *string) func(string) error {
		return func(value string) error {
			if value == "" || *dst != "" {
				return errInput
			}
			*dst = value
			return nil
		}
	}
	fs.Func("in", "Go binary, Full Linux ZIP or Android development AAR/APK", setOnce(&source))
	fs.Func("apk", "embedded Android ARM64 package including its Go core", setOnce(&apk))
	fs.Func("android-full", "standalone Android Full ARM64 development APK", setOnce(&androidFull))
	fs.Func("member", "one supported Linux program or Android ARM64 core entry", setOnce(&member))
	fs.Func("runner-rebuild", "offline Linux Runner reproduction from this trusted checkout (amd64 or arm64)", setOnce(&evidence.runnerArch))
	fs.Func("desktop-lock", "match desktop notices to package-lock.json", setOnce(&evidence.desktopLock))
	fs.Func("web-root", "match the Linux server to the dashboard's dist and package-lock.json", setOnce(&evidence.webRoot))
	fs.Func("out", "new CycloneDX JSON file", setOnce(&dest))
	fs.Func("check", "verify an existing inventory against this program", setOnce(&check))
	err := fs.Parse(args)
	single := source != "" && apk == "" && androidFull == "" && evidence.supports(source, member)
	wholeAPK := (apk != "") != (androidFull != "") && source == "" && member == "" && evidence == (buildEvidence{})
	if err != nil || !(single || wholeAPK) || (dest == "") == (check == "") || fs.NArg() != 0 {
		fmt.Fprintln(diag, "Usage of phase3-bom")
		fs.SetOutput(diag)
		fs.PrintDefaults()
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if androidFull != "" {
		err = runAndroidFull(ctx, androidFull, dest, check)
	} else if apk != "" {
		err = runAPK(ctx, apk, dest, check)
	} else {
		err = run(ctx, source, member, dest, check, evidence)
	}
	if err != nil {
		fmt.Fprintln(diag, "Inventory:", err)
		return 1
	}
	return 0
}

type buildEvidence struct {
	desktopLock, webRoot, runnerArch string
}

func (e buildEvidence) supports(source, member string) bool {
	switch {
	case e.runnerArch != "":
		return e.webRoot == "" && e.desktopLock == "" && member == "" && filepath.Base(source) == runnerName &&
			(e.runnerArch == "amd64" || e.runnerArch == "arm64")
	case e.desktopLock != "":
		return e.webRoot == "" && member == "" && filepath.Base(source) == desktopName
	case e.webRoot != "":
		return member == "" && filepath.Base(source) == serverName
	default:
		return true
	}
}

func run(ctx context.Context, source, member, dest, check string, evidence buildEvidence) error {
	if !evidence.supports(source, member) {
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
	var doc *bom.Document
	if evidence.runnerArch != "" {
		doc, err = runnerInventory(ctx, evidence.runnerArch, data, info)
	} else {
		doc, err = goInventory(name, sha256.Sum256(data), info)
	}
	if err != nil {
		return err
	}
	if evidence.desktopLock != "" {
		if err := addDesktop(ctx, source, evidence.desktopLock, data, info, doc); err != nil {
			return err
		}
	}
	if evidence.webRoot != "" {
		if err := addDashboard(ctx, evidence.webRoot, data, info, doc); err != nil {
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
	case "bin/tailscale", "bin/tailscaled", "bin/observer-agent-full", "bin/observer-migrate", "bin/tailnet-observer", aarCore, apkCore:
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
			if entry != nil {
				return nil, errInput
			}
			entry = f
		}
	}
	return archiveMember(ctx, entry, maxBinary)
}

func archiveMember(ctx context.Context, entry *zip.File, limit int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if entry == nil || limit <= 0 || !entry.Mode().IsRegular() || entry.UncompressedSize64 == 0 || entry.UncompressedSize64 > uint64(limit) {
		return nil, errInput
	}
	f, err := entry.Open()
	if err != nil {
		return nil, errInput
	}
	b, err := bounded(ctx, f, int64(entry.UncompressedSize64))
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
	return rootedFile(ctx, nil, path, limit)
}

func rootedFile(ctx context.Context, root *os.Root, path string, limit int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	lstat, open := os.Lstat, os.Open
	if root != nil {
		lstat, open = root.Lstat, root.Open
	}
	st, err := lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > limit {
		return nil, errInput
	}
	f, err := open(path)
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

func dependency(d *debug.Module, mobile map[string]bool, fullDaemon bool) (bom.Component, error) {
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
					d.Path == metaTS && rep.Path == "../metacubex-tailscale" ||
					fullDaemon && pinned.IsFullTransport(d)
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
		if name == "libobserver.so" {
			mobile, err = androidFullModules(info, values)
		} else {
			mobile, err = androidModules(name, info, values)
		}
		if err != nil {
			return nil, err
		}
		kind = "library"
	} else if name == "libobserver.so" || name == filepath.Base(aarCore) || name == filepath.Base(apkCore) ||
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
	fullDaemon := info.Main.Path == "tailscale.com" && info.Path == "tailscale.com/cmd/tailscaled" &&
		strings.Contains(","+values["-tags"]+",", ",observer_full,")
	seen := map[string]bool{}
	for _, d := range info.Deps {
		c, err := dependency(d, mobile, fullDaemon)
		if err != nil || seen[d.Path] {
			return nil, errInfo
		}
		seen[d.Path] = true
		doc.Components = append(doc.Components, c)
	}
	return doc, nil
}
