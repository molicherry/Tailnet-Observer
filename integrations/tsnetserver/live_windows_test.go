package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSessionDirectory(t *testing.T) {
	dir, err := liveDir()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if clearSession(dir) != nil {
			t.Error("temporary directory cleanup failed")
		}
	}()
	if err := os.WriteFile(filepath.Join(dir, "snapshot.sqlite"), []byte("example"), 0600); err != nil {
		t.Fatal("cannot write to session")
	}
	if openApproval("https://example.invalid") == nil {
		t.Fatal("browser destination not rejected")
	}
}
