package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBusyBoxMonitorRequiresPinnedManagementKit(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	for _, tc := range []struct {
		dir, path, pin string
		race, valid    bool
	}{
		{"", "", "", false, true},
		{"release", "installed.zip", sum, false, true},
		{"", "installed.zip", sum, false, false},
		{"release", "", sum, false, false},
		{"release", "installed.zip", "", false, false},
		{"release", "installed.zip", sum, true, false},
		{"release", "installed.zip", sum[:62], false, false},
		{"release", "installed.zip", strings.ToUpper(sum), false, false},
		{"release", "installed.zip", strings.Repeat("g", 64), false, false},
	} {
		if validMonitorBuild(tc.dir, tc.path, tc.pin, tc.race) != tc.valid {
			t.Errorf("unexpected flags result for %+v", tc)
		}
	}
}

func TestBusyBoxMonitorRejectsUntrustedBaseBeforeExtraction(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, name := range []string{"../untrusted", "observer-migrate", "BUSYBOX.md", "SHA256SUMS"} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte("synthetic")); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "test.zip")
	if err := os.WriteFile(path, b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	for _, pin := range []string{strings.Repeat("0", 64), fmt.Sprintf("%x", sha256.Sum256(b.Bytes()))} {
		if kit, op, err := monitorBase(t.Context(), dir, path, pin); err == nil || kit != "" || op != "" {
			t.Fatal("unexpected pin from invalid base")
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatal("wrote before validating the archive")
	}
}
