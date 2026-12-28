//go:build integration && androidapk

package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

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
