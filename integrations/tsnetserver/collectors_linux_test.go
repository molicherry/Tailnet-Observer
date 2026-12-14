package main

import (
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
)

func TestCollectorLocalServiceAccount(t *testing.T) {
	_, s := fixture()
	s.ServerIP = "100.64.0.1"
	dir := writeConfig(t, s, "")
	cfg, err := loadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !serviceAccount() {
		if _, err := collectorStore(t.Context(), dir, cfg, false); err == nil {
			t.Fatal("opened as privileged user")
		}
		if err := run(t.Context(), []string{"collector-list", dir}); err == nil {
			t.Fatal("managed as privileged user")
		}
		return
	}
	if err := run(t.Context(), []string{"collector-list", dir}); err == nil {
		t.Fatal("CLI created store")
	}
	a, err := collectorStore(t.Context(), dir, cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	digest := sha256.Sum256([]byte("synthetic"))
	agent, binding := ingest.CollectorIdentity(s.Namespace, "second", digest)
	if _, err := a.Request(t.Context(), s.Namespace, "second", digest, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"collector-target", dir}, {"collector-list", dir}, {"collector-approve", dir, agent}} {
		if err := run(t.Context(), args); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Check(t.Context(), agent, binding.InstanceID, "second", digest); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"collector-revoke", dir, agent}); err != nil {
		t.Fatal(err)
	}
	if err := a.Check(t.Context(), agent, binding.InstanceID, "second", digest); !errors.Is(err, storage.ErrCollectorDenied) {
		t.Fatal(err)
	}
	if err := os.Symlink("other", filepath.Join(dir, "collectors.sqlite-wal")); err != nil {
		t.Fatal(err)
	}
	if _, err := serviceDatabasePath(dir, "collectors.sqlite", true); err == nil {
		t.Fatal("symlink accepted")
	}
}

func TestCollectorLinuxDirectoryProtection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, writerFile)
	if err := os.WriteFile(path, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if checkWriterFile(path) == nil {
		t.Fatal("world-readable profile")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, filepath.Join(dir, "another")); err != nil {
		t.Fatal(err)
	}
	if checkWriterFile(path) == nil {
		t.Fatal("hard-linked profile")
	}
	link := filepath.Join(t.TempDir(), "redirect")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if err := checkLiteDir(link, false); err == nil {
		t.Fatal("symlink directory accepted")
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := checkLiteDir(dir, false); err == nil {
		t.Fatal("open directory accepted")
	}
}
