package pinned

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestStageDesktop(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	write := func(path, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	staging := func() string {
		t.Helper()
		dir, err := os.MkdirTemp(root, "stage-")
		if err != nil {
			t.Fatal(err)
		}
		return dir
	}
	const module = "replace github.com/molicherry/Tailnet-Observer => "
	write("desktop/go.mod", module+"..\r\n")
	write("desktop/go.sum", "sums")
	write("desktop/app_windows.go", "package main")
	write("desktop/app_windows_test.go", "package main")
	write("desktop/frontend/dist/assets/app.js", "bundle")
	write("desktop/frontend/src/app.ts", "original")
	dir := staging()
	if err := stageDesktop(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"go.mod":                      module + "..\n",
		"go.sum":                      "sums",
		"app_windows.go":              "package main",
		"frontend/dist/assets/app.js": "bundle",
	} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(data) != want {
			t.Fatalf("wrong staged %s: %q, %v", name, data, err)
		}
	}
	for _, name := range []string{"app_windows_test.go", "frontend/src/app.ts"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected staged %s: %v", name, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := stageDesktop(ctx, staging()); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
	write("desktop/go.mod", module+"../other\n")
	if err := stageDesktop(t.Context(), staging()); err == nil {
		t.Fatal("unexpected root module accepted")
	}
	write("desktop/go.mod", module+"..\n")
	write("desktop/leftover_windows_amd64.syso", "stale")
	if err := stageDesktop(t.Context(), staging()); err == nil {
		t.Fatal("pre-existing object accepted")
	}
}
