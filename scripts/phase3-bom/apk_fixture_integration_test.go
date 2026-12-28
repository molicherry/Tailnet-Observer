//go:build integration && (androidapk || androidfullapk)

package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"io"
	"testing"
)

var (
	apkInput  = flag.String("android-apk", "", "absolute path of the independently checked or locally assembled APK")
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
