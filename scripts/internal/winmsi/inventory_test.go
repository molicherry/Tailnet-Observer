package winmsi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	bom "github.com/molicherry/Tailnet-Observer/scripts/internal/cyclonedx"
)

func testMembers(t *testing.T) []file {
	t.Helper()
	var files []file
	for i, name := range payload {
		f := file{ID: fmt.Sprintf("F%03d", i+1), Name: name, Size: int64(len(name)), Sum: sha256.Sum256([]byte(name))}
		if name == "wintun.dll" {
			raw, err := hex.DecodeString("e5da8447dc2c320edc0fc52fa01885c103de8c118481f683643cacc3220dafce")
			if err != nil {
				t.Fatal(err)
			}
			f.Size, f.Sum = 427552, [32]byte(raw)
		}
		files = append(files, f)
	}
	return files
}

// For the native integration check, read every source file independently.
// In particular, BUILD.txt in the MSI does not include the outside proof.
func checkRealInventory(t *testing.T, stage, out string) {
	t.Helper()
	var files []file
	for i, name := range payload {
		data, err := os.ReadFile(filepath.Join(stage, name))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, file{ID: fmt.Sprintf("F%03d", i+1), Name: name, Size: int64(len(data)), Sum: sha256.Sum256(data)})
	}
	verifyFileInventory(t, out, files)
}

func verifyFileInventory(t *testing.T, dir string, files []file) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, inventoryName))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, fileName))
	if err != nil {
		t.Fatal(err)
	}
	var doc bom.Document
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	app := doc.Metadata.Component
	want := fmt.Sprintf("%x", sha256.Sum256(data))
	if app.Type != "file" || app.Name != fileName || app.Version != "0.0.1" || app.Ref != "sha256:"+want || len(app.Hashes) != 1 || app.Hashes[0].Content != want || len(app.Properties) != 3 ||
		app.Properties[1].Value != "v0.0.0-dev" || app.Properties[2].Value != "amd64" || len(doc.Components) != len(files) || len(doc.Compositions) != 1 || doc.Compositions[0].Aggregate != "incomplete" || bytes.Contains(raw, []byte(filepath.ToSlash(dir))) {
		t.Fatal("installer metadata mismatch")
	}
	seen := map[string]bool{}
	for _, c := range doc.Components {
		if c.Type != "file" || seen[c.Name] || len(c.Hashes) != 1 || c.Hashes[0].Algorithm != "SHA-256" || len(c.Properties) < 2 {
			t.Fatal("unexpected MSI member")
		}
		seen[c.Name] = true
		matched := false
		for _, f := range files {
			if c.Name == f.Name && c.Properties[0].Value == f.ID && c.Properties[1].Value == strconv.FormatInt(f.Size, 10) && c.Hashes[0].Content == hex.EncodeToString(f.Sum[:]) {
				matched = true
			}
		}
		if !matched {
			t.Fatal("member digest, size or id mismatch")
		}
		if c.Name == "wintun.dll" {
			if c.Version != "0.14.1" || len(c.Properties) != 3 || c.Properties[2].Value != archiveHash {
				t.Fatal("driver provenance")
			}
		} else if c.Version != "" || len(c.Properties) != 2 {
			t.Fatal("unexpected inferred version")
		}
	}
}

func TestFileInventory(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	members := testMembers(t)
	if err := writeInventory(ctx, dir, members); !errors.Is(err, errInventory) {
		t.Fatal("missing artifact")
	}
	msi := filepath.Join(dir, fileName)
	if err := os.WriteFile(msi, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeInventory(ctx, dir, members); !errors.Is(err, errInventory) {
		t.Fatal("empty artifact")
	}
	if err := os.WriteFile(msi, bytes.Repeat([]byte("test"), 35000), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeInventory(ctx, dir, members); err != nil {
		t.Fatal(err)
	}
	verifyFileInventory(t, dir, members)
	if err := writeInventory(ctx, dir, members); !errors.Is(err, errInventory) {
		t.Fatal("overwrote report")
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if err := writeInventory(stopped, dir, members); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled inspection")
	}
	if _, err := packageInventory(stopped, [32]byte{1}, members); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled plan")
	}
	if _, err := packageInventory(ctx, [32]byte{}, members); !errors.Is(err, errInventory) {
		t.Fatal("missing MSI digest")
	}
}

func TestRejectMemberEvidence(t *testing.T) {
	for name, change := range map[string]func([]file) []file{
		"missing":        func(f []file) []file { return f[1:] },
		"extra":          func(f []file) []file { return append(f, f[0]) },
		"duplicate":      func(f []file) []file { f[0] = f[1]; return f },
		"order":          func(f []file) []file { f[0], f[1] = f[1], f[0]; return f },
		"untrusted-name": func(f []file) []file { f[0].Name = "other.exe"; return f },
		"id":             func(f []file) []file { f[2].ID = "F002"; return f },
		"size":           func(f []file) []file { f[0].Size = 0; return f },
		"over":           func(f []file) []file { f[2].Size = (128 << 20) + 1; return f },
		"no-digest":      func(f []file) []file { f[0].Sum = [32]byte{}; return f },
		"driver": func(f []file) []file {
			for i := range f {
				if f[i].Name == "wintun.dll" {
					f[i].Sum[1] ^= 1
				}
			}
			return f
		},
	} {
		t.Run(name, func(t *testing.T) {
			if b, err := packageInventory(t.Context(), [32]byte{1}, change(testMembers(t))); !errors.Is(err, errInventory) || b != nil {
				t.Fatal("invalid inventory accepted")
			}
		})
	}
}
