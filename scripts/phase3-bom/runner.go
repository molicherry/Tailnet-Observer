package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	bom "github.com/molicherry/Tailnet-Observer/scripts/internal/cyclonedx"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

const (
	runnerName    = "observer-derp-runner"
	runnerModule  = "github.com/molicherry/Tailnet-Observer"
	runnerCommand = "cmd/" + runnerName
	runnerTags    = "ts_omit_logtail"
	runnerList    = "{{if .Standard}}std {{.ImportPath}}{{else if .Module}}{{if .Module.Main}}main {{.Module.Path}} {{.ImportPath}}{{else}}external{{end}}{{else}}unknown{{end}}"
)

// ADR-0109. Absence of a third-party module table is not proof of an
// empty dependency set. Require both the source graph and an exact rebuild.
// No argument, build setting or path from the input ELF is passed to Go.
var runnerPackages = [...]string{
	runnerCommand, "internal/derpipc", "internal/runner", "pkg/protocol", "pkg/protocol/derp",
}

var errRunner = errors.New("unable to reproduce the Linux Runner from the trusted checkout")

func runnerMetadata(arch string, info *debug.BuildInfo) bool {
	if info == nil || info.GoVersion != pinned.OfficialGo || info.Path != runnerModule+"/"+runnerCommand ||
		info.Main != (debug.Module{Path: runnerModule, Version: "(devel)"}) || len(info.Deps) != 0 {
		return false
	}
	want := map[string]string{
		"GOOS": "linux", "GOARCH": arch, "CGO_ENABLED": "0", "-buildmode": "exe",
		"-compiler": "gc", "-tags": runnerTags, "-trimpath": "true",
	}
	switch arch {
	case "amd64":
		want["GOAMD64"] = "v1"
	case "arm64":
		want["GOARM64"] = "v8.0"
	default:
		return false
	}
	seen := make(map[string]bool)
	for _, s := range info.Settings {
		if seen[s.Key] {
			return false
		}
		seen[s.Key] = true
		if s.Key == "DefaultGODEBUG" {
			continue // Not part of the inventory. The rebuilt bytes must still match.
		}
		if v, ok := want[s.Key]; !ok || s.Value != v {
			return false
		}
		delete(want, s.Key)
	}
	return len(want) == 0
}

func runnerGraph(raw []byte) (int, error) {
	want := make(map[string]bool)
	for _, p := range runnerPackages {
		want[runnerModule+"/"+p] = true
	}
	std := make(map[string]bool)
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		return 0, errRunner
	}
	for _, line := range strings.Split(string(raw[:len(raw)-1]), "\n") {
		parts := strings.Split(strings.TrimSuffix(line, "\r"), " ")
		switch {
		case len(parts) == 2 && parts[0] == "std" && validModule(parts[1]) &&
			!strings.Contains(strings.SplitN(parts[1], "/", 2)[0], ".") && !std[parts[1]]:
			std[parts[1]] = true
		case len(parts) == 3 && parts[0] == "main" && parts[1] == runnerModule && want[parts[2]]:
			delete(want, parts[2])
		default:
			return 0, errRunner
		}
	}
	if len(want) != 0 || !std["runtime"] || !std["os"] {
		return 0, errRunner
	}
	return len(std), nil
}

type runnerOutput struct{ data bytes.Buffer }

func (b *runnerOutput) Write(p []byte) (int, error) {
	if len(p) > (64<<10)-b.data.Len() {
		return 0, errRunner
	}
	return b.data.Write(p)
}

func runnerGo(ctx context.Context, arch string, output io.Writer, args ...string) error {
	cmd := exec.CommandContext(ctx, "go", args...)
	if cmd.Err != nil || !filepath.IsAbs(cmd.Path) {
		return errRunner
	}
	cmd.WaitDelay = 3 * time.Second
	cmd.Stdout = output
	cmd.Env = append(cmd.Environ(),
		"GOENV=off", "GOFLAGS=", "GOWORK=off", "GOTOOLCHAIN=local", "GOEXPERIMENT=",
		"GOVCS=*:off", "GOPROXY=off", "GONOPROXY=none", "GO111MODULE=on",
		"GOOS=linux", "GOARCH="+arch, "GOAMD64=v1", "GOARM64=v8.0", "CGO_ENABLED=0")
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errRunner // Never copy host paths or compiler diagnostics into an inventory.
	}
	return nil
}

func runnerInventory(parent context.Context, arch string, program []byte, info *debug.BuildInfo) (doc *bom.Document, err error) {
	if !runnerMetadata(arch, info) {
		return nil, errInfo
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var graph runnerOutput
	if err := runnerGo(ctx, arch, &graph, "list", "-deps", "-mod=readonly", "-buildvcs=false", "-tags="+runnerTags, "-f", runnerList, "./"+runnerCommand); err != nil {
		return nil, err
	}
	std, err := runnerGraph(graph.data.Bytes())
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "observer-runner-bom-")
	if err != nil {
		return nil, errRunner
	}
	defer func() {
		if cleanup := os.RemoveAll(dir); cleanup != nil {
			doc, err = nil, errors.Join(err, errRunner)
		}
	}()
	file := filepath.Join(dir, runnerName)
	if err := runnerGo(ctx, arch, io.Discard, "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-tags="+runnerTags, "-ldflags=-s -w", "-o", file, "./"+runnerCommand); err != nil {
		return nil, err
	}
	rebuilt, err := regular(ctx, file, maxBinary)
	if err != nil || !bytes.Equal(program, rebuilt) {
		return nil, errRunner
	}
	return runnerDocument(arch, sha256.Sum256(program), std), ctx.Err()
}

func runnerDocument(arch string, digest [32]byte, std int) *bom.Document {
	doc := bom.New("application", runnerName, digest,
		bom.Property{Name: "observer:scope", Value: "Go source dependency graph and matching local rebuild. No assurance of complete licenses, external assets, provenance or signatures."},
		bom.Property{Name: "go:main", Value: runnerModule},
		bom.Property{Name: "go:package", Value: runnerModule + "/" + runnerCommand},
		bom.Property{Name: "go:toolchain", Value: pinned.OfficialGo},
		bom.Property{Name: "go:os", Value: "linux"},
		bom.Property{Name: "go:arch", Value: arch},
		bom.Property{Name: "go:cgo", Value: "0"},
		bom.Property{Name: "go:main-packages", Value: strings.Join(runnerPackages[:], ",")},
	)
	doc.Components = []bom.Component{{
		Type: "library", Name: "stdlib", Version: pinned.OfficialGo,
		Properties: []bom.Property{{Name: "go:standard-package-count", Value: strconv.Itoa(std)}},
	}}
	return doc
}
