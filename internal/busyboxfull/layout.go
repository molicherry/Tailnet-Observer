// Package busyboxfull describes the ARM64 offline package only. It does not
// authorize an update, load a client profile or select a network service.
package busyboxfull

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"strings"
)

const (
	Archive  = "observer-full-linux-arm64-busybox.zip"
	Stage    = "/opt/.observer-full-arm64.stage"
	Root     = "/opt/observer-full"
	Manifest = "SHA256SUMS"
)

var ErrInvalid = errors.New("invalid BusyBox Full installation")

// Fixed order shared by the builder and the client. Never obtain a path to
// open from SHA256SUMS or from the invoking administrator's environment.
func Files() []string {
	return []string{
		"bin/tailscaled", "bin/tailscale", "bin/observer-agent-full", "bin/tailnet-observer",
		"BUILD.txt", "README.md", "licenses/LICENSE", "licenses/NOTICE",
		"licenses/Go-LICENSE", "licenses/Tailscale-LICENSE", "licenses/Tailscale-PATENTS", "licenses/tailscale.md",
	}
}

// Verify checks the complete tree and the exact manifest grammar. The
// independently communicated ZIP digest is the trust anchor at installation.
func Verify(ctx context.Context, tree fs.FS, check func(string, fs.FileInfo) bool) error {
	expected := map[string]bool{".": true, "bin": true, "licenses": true, Manifest: false}
	for _, name := range Files() {
		expected[name] = false
	}
	err := fs.WalkDir(tree, ".", func(name string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		dir, ok := expected[name]
		if err != nil || !ok || d.IsDir() != dir || d.Type()&fs.ModeSymlink != 0 {
			return ErrInvalid
		}
		st, e := d.Info()
		if e != nil || (!dir && (!st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > 128<<20)) ||
			(name == Manifest && st.Size() > 4096) || !check(name, st) {
			return ErrInvalid
		}
		delete(expected, name)
		return nil
	})
	if err != nil {
		return err
	}
	if len(expected) != 0 {
		return ErrInvalid
	}
	manifest, err := fs.ReadFile(tree, Manifest)
	if err != nil {
		return err
	}
	var want strings.Builder
	buf := make([]byte, 64<<10)
	for _, name := range Files() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		f, err := tree.Open(name)
		if err != nil {
			return err
		}
		h := sha256.New()
		n, readErr := io.CopyBuffer(h, io.LimitReader(contextReader{ctx, f}, (128<<20)+1), buf)
		if err := errors.Join(readErr, f.Close()); err != nil {
			return err
		}
		if n == 0 || n > 128<<20 {
			return ErrInvalid
		}
		want.WriteString(hex.EncodeToString(h.Sum(nil)) + "  " + name + "\n")
	}
	if want.String() != string(manifest) {
		return ErrInvalid
	}
	return ctx.Err()
}

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}
