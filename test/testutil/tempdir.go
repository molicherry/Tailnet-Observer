// Package testutil provides fixtures for Observer tests.
package testutil

import (
	"path/filepath"
	"testing"
)

// TempDir resolves only the directory created by the test harness. Windows
// runners may use an 8.3 alias in TEMP, while private state requires the
// canonical path. Never normalize the caller-supplied paths under test.
func TempDir(t testing.TB) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal("resolve temporary fixture directory", err)
	}
	return dir
}
