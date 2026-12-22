//go:build integration && msireadback && msiprepare

package winmsi

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

func TestReadbackEnvelope(t *testing.T) {
	for _, tc := range []string{"valid", "missing", "extra", "duplicate", "path", "link", "compressed", "long", "occupied", "canceled"} {
		t.Run(tc, func(t *testing.T) {
			var buf bytes.Buffer
			w := zip.NewWriter(&buf)
			for i, part := range transferParts {
				h := &zip.FileHeader{Name: part.name, Method: zip.Store}
				n := 1
				if i == 1 {
					switch tc {
					case "missing":
						continue
					case "duplicate":
						h.Name = release.Manifest
					case "path":
						h.Name = "nested/" + h.Name
					case "link":
						h.SetMode(os.ModeSymlink | 0600)
					case "compressed":
						h.Method = zip.Deflate
					case "long":
						n = ed25519.SignatureSize + 1
					}
				}
				dst, err := w.CreateHeader(h)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := dst.Write(make([]byte, n)); err != nil {
					t.Fatal(err)
				}
			}
			if tc == "extra" {
				if _, err := w.Create("extra"); err != nil {
					t.Fatal(err)
				}
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			z, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc == "canceled" {
				cancel()
			}
			dir := t.TempDir()
			first := filepath.Join(dir, release.Manifest)
			if tc == "occupied" {
				if err := os.WriteFile(first, []byte("untouched"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			err = unpackTransfer(ctx, z, dir)
			switch tc {
			case "valid":
				if err != nil {
					t.Fatal(err)
				}
			case "canceled":
				if !errors.Is(err, context.Canceled) {
					t.Fatal("cancellation lost")
				}
			default:
				if !errors.Is(err, errInventory) {
					t.Fatal("invalid test envelope accepted", err)
				}
			}
			if tc == "occupied" {
				if b, err := os.ReadFile(first); err != nil || string(b) != "untouched" {
					t.Fatal("preexisting file changed")
				}
			}
		})
	}
}

var (
	testMSI = flag.String("unsigned-msi-dir", "", "absolute path to the fresh x64 development installer directory")
	testOut = flag.String("msi-test-out", "", "absolute path to a new private output directory")
)

// Builder only. Do not accept an external signing key or modify the release.
// The verifier build omits this file and receives only the public key.
func TestPrepareMSIReadback(t *testing.T) {
	if !filepath.IsAbs(*testMSI) || !filepath.IsAbs(*testOut) {
		t.Fatal("pass the development MSI directory and a new output directory")
	}
	ctx := t.Context()
	src, err := payloadRoot(ctx, *testMSI)
	if err != nil {
		t.Fatal("missing source")
	}
	defer func() {
		if err := src.Close(); err != nil {
			t.Error("close source", err)
		}
	}()
	names, err := os.ReadDir(*testMSI)
	if err != nil || len(names) != len(transferParts)-1 {
		t.Fatal("expected only the unsigned installer and its sidecars")
	}
	dir := t.TempDir()
	var buf bytes.Buffer
	archive := zip.NewWriter(&buf)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal("test key generation failed")
	}
	defer clear(priv)
	var sig []byte
	for _, part := range transferParts {
		var data bytes.Buffer
		if part.name == release.Signature {
			data.Write(sig)
		} else if _, err := measureFile(ctx, src, part.name, part.max, &data); err != nil {
			t.Fatal("unexpected input", part.name, err)
		}
		if part.name == release.Manifest {
			sig = ed25519.Sign(priv, data.Bytes())
			clear(priv)
		}
		if err := os.WriteFile(filepath.Join(dir, part.name), data.Bytes(), 0600); err != nil {
			t.Fatal("write isolated reference")
		}
		dst, err := archive.CreateHeader(&zip.FileHeader{Name: part.name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := data.WriteTo(dst); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil || buf.Len() > 64<<20 {
		t.Fatal("invalid test archive", err)
	}
	if err := release.Verify(ctx, dir, release.Target{Arch: "amd64", Version: kitVersion}, pub); err != nil {
		t.Fatal("signature did not match the development build", err)
	}
	if err := os.Mkdir(*testOut, 0700); err != nil {
		t.Fatal("new output directory required")
	}
	for _, item := range []struct {
		name string
		body []byte
	}{{"test-public.hex", []byte(hex.EncodeToString(pub))}, {"test-only.zip", buf.Bytes()}} {
		f, err := os.OpenFile(filepath.Join(*testOut, item.name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal("new output file required")
		}
		n, writeErr := f.Write(item.body)
		if err := errors.Join(writeErr, f.Close()); err != nil || n != len(item.body) {
			t.Fatal("incomplete test output", err)
		}
	}
}
