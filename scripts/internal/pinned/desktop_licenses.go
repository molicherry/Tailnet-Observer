package pinned

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"unicode/utf8"
)

// The Vite lockfile covers the UI, not the Go libraries linked into the
// desktop. Keep the frontend notices intact and put the native terms in
// the existing Wails-LICENSE.txt member of both signed inventories.
func DesktopLicenses(ctx context.Context, dir, exe, arch string) ([]byte, error) {
	info, err := buildinfo.ReadFile(exe)
	if err != nil || info.Path != "github.com/molicherry/Tailnet-Observer/desktop" || !desktopPins(info) {
		return nil, errors.New("unexpected desktop runtime or dependencies")
	}
	if arch != "amd64" && arch != "arm64" {
		return nil, errors.New("invalid desktop architecture")
	}
	var list bytes.Buffer
	if err := Run(ctx, dir, []string{"GOOS=windows", "GOARCH=" + arch, "CGO_ENABLED=0"}, nil, &list, "go",
		"list", "-deps", "-mod=readonly", "-tags=desktop,production,ts_omit_logtail",
		"-f", "{{if .Module}}{{.Module.Path}}|{{.Module.Version}}|{{.Module.Dir}}{{end}}", "."); err != nil {
		return nil, err
	}
	return desktopTerms(ctx, info.Deps, strings.ReplaceAll(list.String(), "\r\n", "\n"))
}

func desktopTerms(ctx context.Context, deps []*debug.Module, list string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Only the project's own root replaces a dependency in a desktop build.
	// Obtain the directories from go list, never from replacement paths in
	// the PE. Local paths must not appear in the published terms.
	dirs := make(map[string]string)
	for _, row := range strings.Split(list, "\n") {
		if row == "" {
			continue
		}
		cols := strings.Split(row, "|")
		if len(cols) != 3 || cols[0] == "" || !filepath.IsAbs(cols[2]) {
			return nil, errors.New("invalid module directory record")
		}
		id := cols[0] + "@" + cols[1]
		if old := dirs[id]; old != "" && old != cols[2] {
			return nil, errors.New("ambiguous module directory")
		}
		dirs[id] = cols[2]
	}
	const project = "github.com/molicherry/Tailnet-Observer"
	ordered := make([]string, 0, len(deps))
	seen := map[string]bool{}
	for _, m := range deps {
		if m == nil || m.Path == "" || m.Version == "" || seen[m.Path] ||
			strings.ContainsAny(m.Path+m.Version, "\r\n\t|@\\") {
			return nil, errors.New("invalid linked module")
		}
		seen[m.Path] = true
		if m.Path == project {
			if m.Replace == nil || m.Version != "v0.0.0" || m.Replace.Version != "(devel)" {
				return nil, errors.New("unexpected Observer desktop module")
			}
		} else if m.Replace != nil {
			return nil, errors.New("unexpected desktop substitution")
		}
		id := m.Path + "@" + m.Version
		if dirs[id] == "" {
			return nil, errors.New("linked module missing from desktop sources")
		}
		ordered = append(ordered, id)
	}
	if !seen[project] || !seen["github.com/wailsapp/wails/v2"] {
		return nil, errors.New("incomplete desktop modules")
	}
	sort.Strings(ordered)
	var out bytes.Buffer
	for _, id := range ordered {
		if err := appendDesktopTerms(ctx, &out, dirs[id], id); err != nil {
			return nil, fmt.Errorf("desktop terms for %s: %w", id, err)
		}
	}
	return out.Bytes(), ctx.Err()
}

func appendDesktopTerms(ctx context.Context, out *bytes.Buffer, dir, id string) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	license := false
	for _, name := range []string{"LICENSE", "LICENSE.md", "LICENSE.txt", "COPYING", "NOTICE", "NOTICE.txt", "PATENTS"} {
		if err := ctx.Err(); err != nil {
			return err
		}
		stat, e := root.Lstat(name)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil || !stat.Mode().IsRegular() || stat.Size() < 1 || stat.Size() > 256<<10 {
			return errors.New("unexpected license file")
		}
		f, e := root.Open(name)
		if e != nil {
			return e
		}
		data, readErr := io.ReadAll(io.LimitReader(f, stat.Size()+1))
		if e = errors.Join(readErr, f.Close()); e != nil {
			return e
		}
		if int64(len(data)) != stat.Size() || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 || len(bytes.TrimSpace(data)) == 0 {
			return errors.New("invalid license text")
		}
		license = license || strings.HasPrefix(name, "LICENSE") || name == "COPYING"
		fmt.Fprintf(out, "----- %s / %s -----\n%s\n\n", id, name, bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")))
		if out.Len() > 1<<20 {
			return errors.New("desktop notices exceed package limit")
		}
	}
	if !license {
		return errors.New("missing license")
	}
	return nil
}
