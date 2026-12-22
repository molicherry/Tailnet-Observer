package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tailscale.com/client/tailscale/apitype"
)

func TestAtomicReceive(t *testing.T) {
	for _, tc := range []struct {
		name, in string
		size     int64
		want     string
	}{
		{"ok", "abc", 3, ""}, {"empty", "", 0, ""}, {"truncated", "ab", 3, "receive-failed"},
		{"extra", "abcd", 3, "receive-failed"}, {"name-race", "abc", 3, "file-exists"},
		{"cancel", "abc", 3, "receive-failed"}, {"identity", "abc", 3, "receive-failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			dir := t.TempDir()
			entry := apitype.WaitingFile{Name: "文档 (1) + test.txt", Size: tc.size}
			dest := filepath.Join(dir, entry.Name)
			result := receiveLocal(ctx, dir, entry, strings.NewReader(tc.in), func() bool {
				switch tc.name {
				case "name-race":
					if err := os.WriteFile(dest, []byte("first"), 0600); err != nil {
						t.Fatal(err)
					}
				case "cancel":
					cancel()
				case "identity":
					return false
				}
				return true
			})
			if result != tc.want {
				t.Fatalf("save result %q, expected %q", result, tc.want)
			}
			files, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if result == "" || tc.name == "name-race" {
				if len(files) != 1 || files[0].Name() != entry.Name {
					t.Fatal("partial or missing result")
				}
				want := tc.in
				if tc.name == "name-race" {
					want = "first"
				}
				b, err := os.ReadFile(dest)
				if err != nil || string(b) != want {
					t.Fatal("missing or overwritten file")
				}
			} else if len(files) != 0 {
				t.Fatal("partial file was left behind")
			}
		})
	}
}

func TestFileBoundaries(t *testing.T) {
	for _, bad := range []string{"", ".", "..", "CON", "nul.txt", "COM1", "dir/a", `dir\b`, "input:stream", "trail. ", " x", "y.", "a\nb", "link.LNK", "a.uRL", "a.library-ms", "q\u202ee.txt", "foo?", "a*", "a\x00b", strings.Repeat("X", 256)} {
		if safeFileName(bad) {
			t.Errorf("accepted alias or unsafe name %q", bad)
		}
	}
	for _, bad := range []string{`\\example.invalid\example\folder`, `\\?\C:\data`, `C:foo`, `.\path`, `C:\data\..\other`, `C:\data\nul`, `C:\`} {
		if localPath(bad) {
			t.Fatal("accepted nonlocal or aliased path")
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "source")
	if err := os.WriteFile(path, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	f, n, err := openSource(t.Context(), path)
	if err != nil || n != 3 {
		t.Fatal("ordinary source unavailable")
	}
	if err := os.WriteFile(path, []byte("new"), 0600); err == nil {
		t.Error("writer was not locked out")
	}
	if err := os.Rename(path, filepath.Join(dir, "other")); err == nil {
		t.Error("replacement was not locked out")
	}
	b, err := io.ReadAll(f)
	if f.Close() != nil || err != nil || !bytes.Equal(b, []byte("abc")) {
		t.Fatal("source changed")
	}
	if err := os.Link(path, filepath.Join(dir, "extra")); err != nil {
		t.Fatal(err)
	}
	if f, _, err := openSource(t.Context(), path); err == nil {
		if e := f.Close(); e != nil {
			t.Fatal(e)
		}
		t.Fatal("hard link accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r := &transferReader{ctx: ctx, source: strings.NewReader("data"), report: func(int64) { t.Fatal("reported after cancellation") }}
	if n, err := r.Read(make([]byte, 4)); n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatal("read after cancellation")
	}
}
