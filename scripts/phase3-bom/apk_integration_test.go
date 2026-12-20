//go:build integration && androidapk

package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"testing"
)

var (
	apkInput  = flag.String("android-apk", "", "absolute path of the independently checked development APK")
	apkDigest = flag.String("apk-sha256", "", "expected lowercase SHA-256 of that APK")
)

// Never modify the APK in place. Copy compressed bytes of unrelated members,
// then check every uncompressed digest before attributing a rejection to the
// intended edit. No modified package is signed, installed or executed.
func changeAPK(t *testing.T, original *zip.Reader, name, edit string, expected map[string]string) []byte {
	t.Helper()
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	changed := false
	put := func(b []byte) {
		t.Helper()
		f, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write(b); err != nil {
			t.Fatal(err)
		}
		changed = true
	}
	for _, f := range original.File {
		if f.Name != name || edit == "duplicate" {
			if err := w.Copy(f); err != nil {
				t.Fatal(err)
			}
			continue
		}
		switch edit {
		case "omit":
			changed = true
		case "mutate", "tail":
			b, err := archiveMember(t.Context(), f, maxBinary)
			if err != nil {
				t.Fatal(err)
			}
			i := 0
			if edit == "tail" {
				i = len(b) - 1
			}
			b[i] ^= 1
			put(b)
		default:
			t.Fatal("new name already present")
		}
	}
	if edit == "add" || edit == "duplicate" {
		put([]byte("synthetic"))
	}
	if err := w.Close(); err != nil || !changed {
		t.Fatal("edit failed")
	}
	r, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	targets, same := 0, 0
	for _, f := range r.File {
		if f.Name == name {
			targets++
			if apkEntryDigest(t, f) == expected[name] {
				same++
			}
		} else if apkEntryDigest(t, f) != expected[f.Name] {
			t.Fatal("unrelated entry changed")
		}
	}
	want, identical := 1, 0
	if edit == "omit" {
		want = 0
	}
	if edit == "duplicate" {
		want, identical = 2, 1
	}
	others := len(expected)
	if _, existed := expected[name]; existed {
		others--
	}
	if targets != want || same != identical || len(r.File)-targets != others {
		t.Fatal("wrong entry count or edit")
	}
	return out.Bytes()
}

func apkEntryDigest(t *testing.T, f *zip.File) string {
	t.Helper()
	if err := t.Context().Err(); err != nil {
		t.Fatal(err)
	}
	r, err := f.Open()
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(r, maxBinary+1))
	if closeErr := r.Close(); err != nil || closeErr != nil || n > maxBinary || uint64(n) != f.UncompressedSize64 {
		t.Fatal("incomplete test archive member")
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func TestAPKReadback(t *testing.T) {
	if !filepath.IsAbs(*apkInput) {
		t.Fatal("supply -android-apk and -apk-sha256")
	}
	ctx := t.Context()
	data, err := regular(ctx, *apkInput, maxBinary)
	if err != nil || digestHex(data) != *apkDigest {
		t.Fatal("development APK digest mismatch")
	}
	dir := t.TempDir()
	report := filepath.Join(dir, "report.json")
	if err := runAPK(ctx, *apkInput, report, ""); err != nil {
		t.Fatal(err)
	}
	if err := runAPK(ctx, *apkInput, "", report); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	hashes := make(map[string]string)
	for _, f := range z.File {
		hashes[f.Name] = apkEntryDigest(t, f)
	}
	for _, tc := range []struct {
		name, file, edit string
		want             error
	}{
		{"missing-library", "lib/arm64-v8a/libsqlite3.so", "omit", errAPK},
		{"duplicate-core", apkCore, "duplicate", errAPK},
		{"additional-library", "lib/arm64-v8a/libother.so", "add", errAPK},
		{"additional-dex", "classes2.dex", "add", errAPK},
		{"another-abi", "lib/x86/libflutter.so", "add", errAPK},
		{"native-header", "lib/arm64-v8a/libapp.so", "mutate", errAPK},
		{"dex", "classes.dex", "mutate", errAPK},
		{"resource", "resources.arsc", "mutate", errAPK},
		{"manifest", "AndroidManifest.xml", "mutate", errAPK},
		{"version", "META-INF/androidx.activity_activity.version", "mutate", errAPK},
		{"unresolved", unresolvedVersion, "mutate", errAPK},
		{"extra-marker", "META-INF/extra.version", "add", errAPK},
		{"client", "firebase-components.properties", "mutate", errAPK},
		{"notice", "META-INF/NOTICE.md", "mutate", errAPK},
		{"flutter", flutterNotices, "mutate", errAPK},
		{"missing-notice", "assets/flutter_assets/assets/images/services/LICENSE.md", "omit", errAPK},
		{"other-resource", "META-INF/com/android/build/gradle/app-metadata.properties", "omit", errMismatch},
		{"other-library", "lib/arm64-v8a/libsqlite3.so", "tail", errMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := changeAPK(t, z, tc.file, tc.edit, hashes)
			path := filepath.Join(t.TempDir(), "copy.apk")
			if err := os.WriteFile(path, payload, 0600); err != nil {
				t.Fatal(err)
			}
			out, check := filepath.Join(dir, "unexpected.json"), ""
			if tc.want == errMismatch {
				out, check = "", report
			}
			if err := runAPK(t.Context(), path, out, check); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if out != "" {
				if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("left an inventory for rejected input")
				}
			}
		})
	}
	if err := runAPK(ctx, *apkInput, "", report); err != nil {
		t.Fatal(err)
	}
}
