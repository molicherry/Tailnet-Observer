package sessionecho

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadSessionFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "choice")
	if r, e := read(t.Context(), path); r != "" || e != nil {
		t.Fatal("missing not passive")
	}
	record := strings.Repeat("0a", 64)
	if e := os.WriteFile(path, []byte(record), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := read(t.Context(), path); e == nil {
		t.Fatal("unexpected permissions")
	}
	if e := os.Chmod(path, 0644); e != nil {
		t.Fatal(e)
	}
	r, e := read(t.Context(), path)
	if (r == record && e == nil) != (os.Geteuid() == 0) {
		t.Fatal("owner validation")
	}
	alias := path + ".link"
	if e := os.Symlink(path, alias); e != nil {
		t.Fatal(e)
	}
	if _, e := read(t.Context(), alias); e == nil {
		t.Fatal("followed link")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := read(ctx, path); e == nil {
		t.Fatal("context ignored")
	}
	if e := os.Link(path, path+".other"); e != nil {
		t.Fatal(e)
	}
	if _, e := read(t.Context(), path); e == nil {
		t.Fatal("accepted multiple links")
	}
}
