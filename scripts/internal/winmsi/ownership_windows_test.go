//go:build windows && amd64

package winmsi

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestOwnerAndRuntimeAgreeOnEveryRegisteredFile(t *testing.T) {
	got, want := ownershipNames(), windowsfull.OwnershipFiles()
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatal("the runtime and the MSI must verify the same files")
	}
}

func buildTestOwner(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	src := filepath.Join(base, "Full")
	if err := os.Mkdir(src, 0700); err != nil {
		t.Fatal(err)
	}
	for i, n := range ownershipNames() {
		if err := os.WriteFile(filepath.Join(src, n), bytes.Repeat([]byte{'x'}, i+1), 0600); err != nil {
			t.Fatal(err)
		}
	}
	dest := filepath.Join(base, "Ownership")
	if err := BuildOwnership(t.Context(), src, dest); err != nil {
		t.Fatal(err)
	}
	if err := BuildOwnership(t.Context(), src, dest); err == nil {
		t.Fatal("overwrote existing package")
	}
	return filepath.Join(dest, release.WindowsOwnerMSI)
}

// Uses only MsiOpenDatabase. The placeholder files are not executable,
// and neither package is installed or passed to a shell.
func TestOwnerDatabaseReadback(t *testing.T) {
	a, err := os.ReadFile(buildTestOwner(t))
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(buildTestOwner(t))
	if err != nil || !bytes.Equal(a, b) {
		for i, n := 0, 0; i < min(len(a), len(b)) && n < 8; i += 128 {
			stop := min(i+128, len(a), len(b))
			if !bytes.Equal(a[i:stop], b[i:stop]) {
				p := i
				for a[p] == b[p] {
					p++
				}
				t.Logf("changed bytes at %d: %x / %x", p, a[p:min(p+20, len(a))], b[p:min(p+20, len(b))])
				n++
			}
		}
		t.Fatal("ownership MSI is not reproducible", err)
	}
}
