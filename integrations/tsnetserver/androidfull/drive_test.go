package androidfull

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tailscale.com/drive"
)

type temporaryTree struct {
	root    string
	touches atomic.Int32
}

func (f *temporaryTree) path(q DocumentRequest) string { return filepath.Join(f.root, q.Path) }
func meta(st os.FileInfo) Document {
	return Document{Label: st.Name(), Folder: st.IsDir(), Bytes: st.Size(), Modified: st.ModTime().UnixMilli()}
}
func (f *temporaryTree) Query(ctx context.Context, q DocumentRequest) ([]Document, error) {
	if ctx.Err() != nil || q.Grant != "example" {
		return nil, os.ErrPermission
	}
	f.touches.Add(1)
	file := f.path(q)
	switch q.Op {
	case "stat":
		st, err := os.Stat(file)
		if err != nil {
			return nil, err
		}
		return []Document{meta(st)}, nil
	case "list":
		list, err := os.ReadDir(file)
		if err != nil {
			return nil, err
		}
		var result []Document
		for _, item := range list {
			st, err := item.Info()
			if err != nil {
				return nil, err
			}
			result = append(result, meta(st))
		}
		return result, nil
	case "mkdir":
		return nil, os.Mkdir(file, 0700)
	case "remove":
		return nil, os.Remove(file)
	case "rename":
		return nil, os.Rename(file, filepath.Join(f.root, q.To))
	}
	return nil, os.ErrPermission
}
func (f *temporaryTree) Open(ctx context.Context, q DocumentRequest) (*os.File, error) {
	if ctx.Err() != nil || q.Grant != "example" {
		return nil, os.ErrPermission
	}
	f.touches.Add(1)
	if q.Op == "write" {
		return os.OpenFile(f.path(q), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0600)
	}
	return os.Open(f.path(q))
}
func serveTree(d *driveFS, mode drive.Permission, op, path, data string) (int, string) {
	req := httptest.NewRequest(op, "http://example.invalid"+path, strings.NewReader(data))
	req.Header.Set("Depth", "1")
	rec := httptest.NewRecorder()
	d.ServeHTTPWithPerms(drive.Permissions{"lab": mode}, rec, req)
	return rec.Code, rec.Body.String()
}
func TestDriveRequiresGrantRegistrationAndCurrentOwner(t *testing.T) {
	tree := &temporaryTree{root: t.TempDir()}
	if err := os.WriteFile(filepath.Join(tree.root, "sample.txt"), []byte("example"), 0600); err != nil {
		t.Fatal(err)
	}
	d := &driveFS{store: tree}
	fs := treeFS{tree, "lab", "example", time.Now().UnixMilli(), false}
	var active atomic.Bool
	active.Store(true)
	same := func(ctx context.Context) bool { return ctx.Err() == nil && active.Load() }
	if d.publish(t.Context(), fs, "marker", same) == nil {
		t.Fatal("published without registration")
	}
	d.SetShares([]*drive.Share{{Name: "lab", Path: "marker"}})
	if err := d.publish(t.Context(), fs, "marker", same); err != nil {
		t.Fatal(err)
	}
	const ro, rw = drive.PermissionReadOnly, drive.PermissionReadWrite
	for _, path := range []string{"/other/x", "/lab/%2e%2e/file", "/lab/.hidden", "/lab/%252e%252e", "/lab/file%5cname", "//lab/x", "/lab/child//name"} {
		if code, _ := serveTree(d, rw, "GET", path, ""); code != 403 {
			t.Errorf("accepted %s: %d", path, code)
		}
	}
	if code, _ := serveTree(d, drive.PermissionNone, "PROPFIND", "/", ""); code != 403 {
		t.Fatal("unauthorized root")
	}
	if code, _ := serveTree(d, rw, "PUT", "/lab/sample.txt", "new"); code != 403 || tree.touches.Load() != 0 {
		t.Fatal("policy widened local read-only")
	}
	if code, data := serveTree(d, ro, "GET", "/lab/sample.txt", ""); code != 200 || data != "example" {
		t.Fatal(code, data)
	}
	if code, data := serveTree(d, ro, "PROPFIND", "/lab/", ""); code != 207 || !strings.Contains(data, "sample.txt") {
		t.Fatal("missing directory", code, data)
	}
	active.Store(false)
	if code, _ := serveTree(d, rw, "GET", "/lab/sample.txt", ""); code != 403 {
		t.Fatal("stale owner")
	}
	active.Store(true)
	d.stop()
	fs.writable = true
	if err := d.publish(t.Context(), fs, "marker", same); err != nil {
		t.Fatal(err)
	}
	if code, _ := serveTree(d, ro, "DELETE", "/lab/sample.txt", ""); code != 403 {
		t.Fatal("local write widened read-only grant")
	}
	if code, _ := serveTree(d, rw, "PUT", "/lab/file.txt", "changed"); code != 201 {
		t.Fatal("put", code)
	}
	if code, data := serveTree(d, rw, "GET", "/lab/file.txt", ""); code != 200 || data != "changed" {
		t.Fatal("updated file")
	}
	if code, _ := serveTree(d, rw, "MKCOL", "/lab/folder", ""); code != 201 {
		t.Fatal("mkdir", code)
	}
	if code, _ := serveTree(d, rw, "DELETE", "/lab/file.txt", ""); code != 204 {
		t.Fatal("delete", code)
	}
	if code, _ := serveTree(d, rw, "DELETE", "/lab", ""); code != 403 {
		t.Fatal("deleted share root")
	}
	a := d.snapshot()
	d.SetShares(nil)
	if code, _ := serveTree(d, rw, "GET", "/lab/sample.txt", ""); code != 403 || a.ctx.Err() == nil {
		t.Fatal("registration removal left access")
	}
}
func TestDriveStopsOpenHandlesAndConcurrentReaders(t *testing.T) {
	tree := &temporaryTree{root: t.TempDir()}
	if err := os.WriteFile(filepath.Join(tree.root, "file"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	fs := treeFS{tree, "lab", "example", 0, true}
	ctx, cancel := context.WithCancel(t.Context())
	f, err := fs.OpenFile(ctx, "/lab/file", os.O_RDONLY, 0)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	cancel()
	if _, err = io.ReadAll(f); !errors.Is(err, os.ErrPermission) {
		t.Fatal("continued reading a revoked handle")
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	d := new(driveFS)
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Go(func() {
			for j := 0; j < 12; j++ {
				d.SetShares([]*drive.Share{{Name: "lab", Path: "marker"}})
				if err := d.publish(t.Context(), fs, "marker", func(context.Context) bool { return true }); err != nil && !errors.Is(err, errUnavailable) {
					t.Error(err)
				}
				if code, _ := serveTree(d, drive.PermissionNone, "GET", "/lab/file", ""); code != 403 {
					t.Error("no grant")
				}
				d.stop()
			}
		})
	}
	wg.Wait()
}
