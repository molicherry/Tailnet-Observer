package main

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestTransientFieldIdentity(t *testing.T) {
	for _, bad := range [][2]int{{0, 0}, {65534, 65534}, {61183, 61183}, {61184, 65534}, {65520, 65520}, {63000, 63001}} {
		if transientIdentity(bad[0], bad[1]) {
			t.Error("unexpected identity")
		}
	}
	if !transientIdentity(61184, 61184) || !transientIdentity(65519, 65519) {
		t.Error("expected dedicated identity")
	}
}

func TestFieldCertificateDirectory(t *testing.T) {
	for _, test := range []struct {
		mode, owner uint32
		private, ok bool
	}{
		{unix.S_IFDIR | 0755, 0, false, true},
		{unix.S_IFDIR | 0775, 0, false, false},
		{unix.S_IFDIR | 0755, 1000, false, false},
		{unix.S_IFDIR | 0700, 1000, true, true},
		{unix.S_IFDIR | 0750, 1000, true, false},
		{unix.S_IFDIR | 0700, 1001, true, false},
		{unix.S_IFLNK | 0700, 1000, true, false},
	} {
		st := unix.Stat_t{Mode: test.mode, Uid: test.owner}
		if validCertDirectory(&st, 1000, test.private) != test.ok {
			t.Errorf("incorrect directory check for %#o, uid %d", test.mode, test.owner)
		}
	}
}

func TestFieldCertificateFile(t *testing.T) {
	dir := t.TempDir()
	parent, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := parent.Close(); err != nil {
			t.Error(err)
		}
	}()
	uid := uint32(os.Geteuid())
	check := func(name string, owner uint32, want string) {
		t.Helper()
		raw, err := readFieldPEM(t.Context(), int(parent.Fd()), name, owner, 4)
		if want == "" {
			if raw != nil || err != errFieldCertificate {
				t.Errorf("unsafe material accepted or detailed error exposed for %s", name)
			}
		} else if err != nil || string(raw) != want {
			t.Error("could not read exact private file contents")
		}
	}
	for name, content := range map[string]string{"ok": "data", "shared": "data", "empty": "", "large": "large"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "ok")
	check("ok", uid, "data")
	check("ok", uid+1, "")
	if err := os.Chmod(path, 0400); err != nil {
		t.Fatal(err)
	}
	check("ok", uid, "data")
	if err := os.Chmod(filepath.Join(dir, "shared"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(dir, "fifo"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"shared", "empty", "large", "missing", ".", "link", "fifo"} {
		check(name, uid, "")
	}
	if err := os.Link(path, filepath.Join(dir, "hardlink")); err != nil {
		t.Fatal(err)
	}
	check("ok", uid, "")
}
