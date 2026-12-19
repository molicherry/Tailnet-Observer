// Package pinned extracts a fixed upstream module into a private staging tree.
package pinned

import (
	"archive/zip"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Extract recomputes Go's h1 hash over the actual uncompressed file names and
// bytes. A cached .ziphash sidecar alone does not verify a local archive.
func Extract(ctx context.Context, archive, dest, upstream, want string) (err error) {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, z.Close()) }()
	slices.SortFunc(z.File, func(a, b *zip.File) int { return cmp.Compare(a.Name, b.Name) })
	h := sha256.New()
	remaining := uint64(256 << 20)
	for _, file := range z.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		name, ok := strings.CutPrefix(file.Name, upstream+"/")
		if !ok || !fs.ValidPath(name) || name == "." || !filepath.IsLocal(name) || strings.ContainsAny(name, "\\:\r\n") ||
			!file.Mode().IsRegular() || file.UncompressedSize64 > remaining {
			return errors.New("unexpected module archive entry")
		}
		remaining -= file.UncompressedSize64
		path := filepath.Join(dest, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return err
		}
		src, err := file.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err != nil {
			return errors.Join(err, src.Close())
		}
		hash := sha256.New()
		n, copyErr := io.Copy(io.MultiWriter(out, hash), io.LimitReader(src, int64(file.UncompressedSize64)+1))
		if err := errors.Join(copyErr, out.Close(), src.Close()); err != nil {
			return err
		}
		if uint64(n) != file.UncompressedSize64 {
			return errors.New("module entry length mismatch")
		}
		fmt.Fprintf(h, "%x  %s\n", hash.Sum(nil), file.Name)
	}
	if "h1:"+base64.StdEncoding.EncodeToString(h.Sum(nil)) != want {
		return errors.New("upstream module checksum mismatch")
	}
	return nil
}
