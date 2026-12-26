package androidfull

import (
	"context"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"golang.org/x/net/webdav"
)

// DocumentStore is implemented by Android's system document picker. Its
// only address is an in-memory grant plus validated, relative path elements.
// Peer input can never choose a provider, content URI or local filename.
type DocumentStore interface {
	Query(context.Context, DocumentRequest) ([]Document, error)
	Open(context.Context, DocumentRequest) (*os.File, error)
}
type DocumentRequest struct{ Grant, Op, Path, To string }
type Document struct {
	Label           string
	Bytes, Modified int64
	Folder          bool
}

func (d Document) Name() string { return d.Label }
func (d Document) Size() int64  { return d.Bytes }
func (d Document) Mode() os.FileMode {
	if d.Folder {
		return os.ModeDir | 0500
	}
	return 0400
}
func (d Document) ModTime() time.Time { return time.UnixMilli(d.Modified) }
func (d Document) IsDir() bool        { return d.Folder }
func (d Document) Sys() any           { return nil }

func validRelative(name string) bool {
	if len(name) > 1024 || strings.Contains(name, "%") || strings.Count(name, "/") >= 12 {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if !safeName(part) {
			return false
		}
	}
	return true
}

type treeFS struct {
	store       DocumentStore
	name, grant string
	created     int64
	writable    bool
}

func (fs treeFS) resolve(raw string) (string, error) {
	if raw == "/" || raw == "" {
		return "", nil
	}
	name := strings.TrimSuffix(strings.TrimPrefix(raw, "/"), "/")
	if !validRelative(name) || (name != fs.name && !strings.HasPrefix(name, fs.name+"/")) {
		return "", os.ErrPermission
	}
	return name, nil
}
func (fs treeFS) child(name string) string {
	if name == fs.name {
		return ""
	}
	return strings.TrimPrefix(name, fs.name+"/")
}
func (fs treeFS) query(ctx context.Context, op, name, to string) ([]Document, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	items, err := fs.store.Query(ctx, DocumentRequest{fs.grant, op, fs.child(name), fs.child(to)})
	if err != nil {
		return nil, err
	}
	if len(items) > 512 {
		return nil, os.ErrPermission
	}
	seen := map[string]bool{}
	for _, d := range items {
		if !safeName(d.Label) || strings.Contains(d.Label, "%") || seen[d.Label] || d.Bytes < 0 {
			return nil, os.ErrPermission
		}
		seen[d.Label] = true
	}
	return items, nil
}
func (fs treeFS) Stat(ctx context.Context, raw string) (os.FileInfo, error) {
	name, err := fs.resolve(raw)
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if name == "" || name == fs.name {
		return Document{Label: path.Base("/" + name), Folder: true, Modified: fs.created}, nil
	}
	items, err := fs.query(ctx, "stat", name, "")
	if err != nil {
		return nil, err
	}
	if len(items) != 1 || items[0].Label != path.Base(name) {
		return nil, os.ErrNotExist
	}
	return items[0], nil
}
func (fs treeFS) Mkdir(ctx context.Context, raw string, _ os.FileMode) error {
	name, err := fs.resolve(raw)
	if !fs.writable || err != nil || fs.child(name) == "" {
		return os.ErrPermission
	}
	_, err = fs.query(ctx, "mkdir", name, "")
	return err
}
func (fs treeFS) RemoveAll(ctx context.Context, raw string) error {
	name, err := fs.resolve(raw)
	if !fs.writable || err != nil || fs.child(name) == "" {
		return os.ErrPermission
	}
	_, err = fs.query(ctx, "remove", name, "")
	return err
}
func (fs treeFS) Rename(ctx context.Context, from, to string) error {
	old, e := fs.resolve(from)
	next, f := fs.resolve(to)
	if !fs.writable || e != nil || f != nil || fs.child(old) == "" || fs.child(next) == "" || path.Dir(old) != path.Dir(next) {
		return os.ErrPermission
	}
	_, err := fs.query(ctx, "rename", old, next)
	return err
}
func (fs treeFS) OpenFile(ctx context.Context, raw string, flag int, _ os.FileMode) (webdav.File, error) {
	name, err := fs.resolve(raw)
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	write := flag != os.O_RDONLY
	if write && (!fs.writable || fs.child(name) == "" || flag != os.O_RDWR|os.O_CREATE|os.O_TRUNC) {
		return nil, os.ErrPermission
	}
	st, err := fs.Stat(ctx, name)
	if err == nil && st.IsDir() {
		if write {
			return nil, os.ErrPermission
		}
		f := &treeFile{ctx: ctx, info: st}
		if name == "" {
			f.children = []os.FileInfo{Document{Label: fs.name, Folder: true, Modified: fs.created}}
		} else {
			entries, err := fs.query(ctx, "list", name, "")
			if err != nil {
				return nil, err
			}
			for _, child := range entries {
				f.children = append(f.children, child)
			}
		}
		return f, nil
	}
	if err != nil && (!write || !os.IsNotExist(err)) {
		return nil, err
	}
	op := "read"
	if write {
		op = "write"
	}
	f, err := fs.store.Open(ctx, DocumentRequest{Grant: fs.grant, Op: op, Path: fs.child(name)})
	if err != nil {
		return nil, err
	}
	if f == nil {
		return nil, os.ErrPermission
	}
	file := &treeFile{ctx: ctx, file: f, label: path.Base(name), write: write}
	if !write {
		file.info = st
	}
	return file, nil
}

type treeFile struct {
	ctx      context.Context
	file     *os.File
	info     os.FileInfo
	label    string
	children []os.FileInfo
	write    bool
}

func (f *treeFile) Close() error {
	if f.file == nil {
		return nil
	}
	return f.file.Close()
}
func (f *treeFile) Read(b []byte) (int, error) {
	if f.ctx.Err() != nil || f.file == nil {
		return 0, os.ErrPermission
	}
	return f.file.Read(b)
}
func (f *treeFile) Write(b []byte) (int, error) {
	if f.ctx.Err() != nil || f.file == nil || !f.write {
		return 0, os.ErrPermission
	}
	return f.file.Write(b)
}
func (f *treeFile) Seek(off int64, whence int) (int64, error) {
	if f.ctx.Err() != nil || f.file == nil {
		return 0, os.ErrPermission
	}
	return f.file.Seek(off, whence)
}
func (f *treeFile) Stat() (os.FileInfo, error) {
	if f.ctx.Err() != nil {
		return nil, f.ctx.Err()
	}
	if f.info != nil {
		return f.info, nil
	}
	st, err := f.file.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil, os.ErrPermission
	}
	return Document{Label: f.label, Bytes: st.Size(), Modified: st.ModTime().UnixMilli()}, nil
}
func (f *treeFile) Readdir(n int) ([]os.FileInfo, error) {
	if f.ctx.Err() != nil || f.file != nil {
		return nil, os.ErrPermission
	}
	if n > 0 && len(f.children) == 0 {
		return nil, io.EOF
	}
	if n <= 0 || n > len(f.children) {
		n = len(f.children)
	}
	batch := f.children[:n]
	f.children = f.children[n:]
	return batch, nil
}
