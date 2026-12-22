package pinned

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/branding"
)

// DesktopModule stages the local application beside its real .syso. The Go
// linker opens object files directly, outside of the source overlay. Keep
// every generated file in this build's private workspace.
func DesktopModule(ctx context.Context, work string) (string, error) {
	dir, err := filepath.Abs(filepath.Join(work, "desktop"))
	if err != nil {
		return "", err
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		return "", err
	}
	if err = stageDesktop(ctx, dir); err != nil {
		return "", err
	}
	if err = os.WriteFile(filepath.Join(dir, "observer.ico"), branding.WindowsIcon(), 0600); err != nil {
		return "", err
	}
	if err = os.WriteFile(filepath.Join(dir, "observer.rc"), []byte("3 ICON \"observer.ico\"\n"), 0600); err != nil {
		return "", err
	}
	if err = Run(ctx, dir, nil, nil, os.Stdout, "windres.exe", "-i", "observer.rc", "-O", "coff", "-o", "observer_windows_amd64.syso"); err != nil {
		return "", err
	}
	return dir, nil
}

func stageDesktop(ctx context.Context, dir string) error {
	root, err := filepath.Abs(".")
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(dir, root)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir("desktop")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".syso") {
			return errors.New("unexpected desktop object in source tree")
		}
		if name != "go.mod" && name != "go.sum" && (!strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go")) {
			continue
		}
		if !entry.Type().IsRegular() {
			return errors.New("expected regular desktop sources")
		}
		b, err := os.ReadFile(filepath.Join("desktop", name))
		if err != nil {
			return err
		}
		if name == "go.mod" {
			const prefix = "replace github.com/molicherry/Tailnet-Observer => "
			src := strings.ReplaceAll(string(b), "\r\n", "\n")
			if strings.Count(src, prefix+"..\n") != 1 {
				return errors.New("unexpected desktop module replacement")
			}
			b = []byte(strings.Replace(src, prefix+"..\n", prefix+filepath.ToSlash(rel)+"\n", 1))
		}
		if err = os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
			return err
		}
	}
	assets := os.DirFS(filepath.Join("desktop", "frontend", "dist"))
	if err = fs.WalkDir(assets, ".", func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			return errors.New("unexpected desktop asset")
		}
		return ctx.Err()
	}); err != nil {
		return err
	}
	return os.CopyFS(filepath.Join(dir, "frontend", "dist"), assets)
}
