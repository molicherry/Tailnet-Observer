//go:build integration && wintunarchive

package windowsfull

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"debug/pe"
	"encoding/hex"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"testing"
)

var originalZip = flag.String("wintun-archive", "", "absolute path to the original Wintun 0.14.1 ZIP")

// Cross-check file metadata for both CPU targets without loading a DLL.
// The machine type is read from the entry itself, independently of its name.
// Pin the entire archive before opening any member. Never extract a ZIP path.
func TestOriginalArchiveDrivers(t *testing.T) {
	const size = 750540
	const digest = "07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51"
	if !filepath.IsAbs(*originalZip) || len(filepath.VolumeName(*originalZip)) != 2 || filepath.Clean(*originalZip) != *originalZip {
		t.Fatal("provide -wintun-archive on a local volume")
	}
	st, err := os.Lstat(*originalZip)
	if err != nil || !st.Mode().IsRegular() || st.Size() != size {
		t.Fatal("expected the original archive")
	}
	f, err := os.Open(*originalZip)
	if err != nil {
		t.Fatal("opening archive")
	}
	raw, err := io.ReadAll(io.LimitReader(f, size+1))
	if errors.Join(err, f.Close()) != nil || len(raw) != size {
		t.Fatal("reading archive")
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != digest {
		t.Fatal("unexpected archive digest")
	}
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal("invalid archive")
	}
	for _, tc := range []struct {
		arch, other string
		machine     uint16
	}{
		{"amd64", "arm64", pe.IMAGE_FILE_MACHINE_AMD64},
		{"arm64", "amd64", pe.IMAGE_FILE_MACHINE_ARM64},
	} {
		t.Run(tc.arch, func(t *testing.T) {
			name := "wintun/bin/" + tc.arch + "/wintun.dll"
			var entry *zip.File
			for _, file := range z.File {
				if file.Name == name {
					if entry != nil {
						t.Fatal("duplicate driver")
					}
					entry = file
				}
			}
			pin := wintun[tc.arch]
			if entry == nil || !entry.Mode().IsRegular() || entry.UncompressedSize64 != uint64(pin.size) || pin.size <= 0 {
				t.Fatal("missing or unexpected driver entry")
			}
			stream, err := entry.Open()
			if err != nil {
				t.Fatal("opening driver entry")
			}
			data, err := io.ReadAll(io.LimitReader(stream, pin.size+1))
			if errors.Join(err, stream.Close()) != nil || int64(len(data)) != pin.size {
				t.Fatal("reading driver entry")
			}
			image, err := pe.NewFile(bytes.NewReader(data))
			if err != nil {
				t.Fatal("invalid PE")
			}
			if image.Close() != nil || image.Machine != tc.machine || image.Characteristics&pe.IMAGE_FILE_DLL == 0 {
				t.Fatal("unexpected PE machine or image type")
			}
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "wintun.dll"), data, 0600); err != nil {
				t.Fatal("cannot stage temporary driver")
			}
			if d, s, err := inspectDriver(t.Context(), dir, tc.other); err != nil || d != "mismatch" || s != "not_checked" {
				t.Fatal("wrong architecture accepted")
			}
			d, s, err := inspectDriver(t.Context(), dir, tc.arch)
			t.Logf("machine=%04x bytes=%d digest=%s authenticode=%s", image.Machine, pin.size, d, s)
			if err != nil || d != "match" || s != "verified_cached" {
				t.Fatal("pinned file and cached trust required")
			}
			if err := CheckPackageDriver(t.Context(), dir); (err == nil) != (tc.arch == "amd64") {
				t.Fatal("x64 installer architecture policy")
			}
		})
	}
}
