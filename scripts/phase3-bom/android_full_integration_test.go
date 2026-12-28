//go:build integration && androidfullapk

package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestStandaloneReadback(t *testing.T) {
	if !filepath.IsAbs(*apkInput) {
		t.Fatal("supply -android-apk and -apk-sha256")
	}
	ctx := t.Context()
	data, err := regular(ctx, *apkInput, maxBinary)
	if err != nil || digestHex(data) != *apkDigest {
		t.Fatal("development APK digest mismatch")
	}
	report := filepath.Join(t.TempDir(), "inventory.json")
	if err := runAndroidFull(ctx, *apkInput, report, ""); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(report)
	if err != nil || !bytes.Contains(raw, []byte(digestHex(data))) || bytes.Contains(raw, []byte("../../build/")) {
		t.Fatal("wrong package inventory")
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	hashes := map[string]string{}
	for _, f := range z.File {
		hashes[f.Name] = apkEntryDigest(t, f)
		if !bytes.Contains(raw, []byte(hashes[f.Name])) || !bytes.Contains(raw, []byte(f.Name)) {
			t.Fatal("unbound member")
		}
	}
	if err := runAndroidFull(ctx, *apkInput, "", report); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		file, edit string
		want       error
	}{
		{fullAPKCore, "omit", errAPK}, {fullAPKCore, "duplicate", errAPK}, {fullAPKCore, "mutate", errAPK},
		{"lib/x86/libobserver.so", "add", errAPK}, {"classes2.dex", "add", errAPK},
		{"classes.dex", "mutate", errAPK}, {"AndroidManifest.xml", "mutate", errAPK},
		{"resources.arsc", "mutate", errAPK}, {"res/drawable/observer.xml", "mutate", errAPK},
		{fullAPKNotices, "omit", errAPK}, {fullAPKNotices, "mutate", errAPK},
		{"classes.dex", "tail", errMismatch}, {"res/drawable/vpn.xml", "tail", errMismatch},
	} {
		t.Run(tc.edit+"-"+tc.file, func(t *testing.T) {
			payload := changeAPK(t, z, tc.file, tc.edit, hashes)
			result, err := androidFullInventory(ctx, payload)
			if err == nil {
				updated, marshalErr := result.Marshal()
				if marshalErr != nil {
					t.Fatal(marshalErr)
				}
				err = storeOrCompare(ctx, updated, "", report)
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
	if err := runAndroidFull(ctx, *apkInput, "", report); err != nil {
		t.Fatal(err)
	}
}
