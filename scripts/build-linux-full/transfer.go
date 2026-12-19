package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	kitName     = "observer-full-linux-amd64.zip"
	volumeBytes = 2 << 20
)

var transferName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

func transferTarget(root, name string) (string, error) {
	if !transferName.MatchString(name) || !filepath.IsLocal(name) {
		return "", errors.New("expected a new directory name under build (letters, digits, underscores and hyphens)")
	}
	dest := filepath.Join(root, name)
	if _, err := os.Lstat(dest); err == nil {
		return "", errors.New("transfer destination already exists")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return dest, nil
}

// Only split the closed ZIP in the builder's private work directory. Publish
// the set in a single rename after checking it against the original digest.
// The builder removes its private work directory on every return.
func publishTransfer(ctx context.Context, tmp, dest string, digest []byte) error {
	dir, err := os.MkdirTemp(filepath.Dir(tmp), "transfer-")
	if err != nil {
		return err
	}
	original := filepath.Join(dir, kitName)
	if err := os.Rename(tmp, original); err != nil {
		return err
	}
	f, err := os.Open(original)
	if err != nil {
		return err
	}
	sums, writeErr := splitKit(ctx, f, dir, digest)
	if err := errors.Join(writeErr, f.Close(), ctx.Err()); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "TRANSFER.sha256"), []byte(sums), 0644); err != nil {
		return err
	}
	if _, err := transferTarget(filepath.Dir(dest), filepath.Base(dest)); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(dir, dest); err != nil {
		return err
	}
	fmt.Printf("SHA256 %x  %s\nTransfer set in %s\n%s", digest, filepath.Join(dest, kitName), dest, sums)
	return nil
}

func splitKit(ctx context.Context, src io.Reader, dir string, digest []byte) (string, error) {
	var sums strings.Builder
	total := sha256.New()
	buf := make([]byte, volumeBytes)
	for i := 1; ; i++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := io.ReadFull(src, buf)
		if err == io.EOF {
			break
		}
		if err != nil && err != io.ErrUnexpectedEOF {
			return "", err
		}
		if i > 999 {
			return "", errors.New("too many transfer volumes")
		}
		name := fmt.Sprintf("full.zip.%03d", i)
		part, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			return "", err
		}
		_, writeErr := io.MultiWriter(part, total).Write(buf[:n])
		if err := errors.Join(writeErr, part.Close()); err != nil {
			return "", err
		}
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(buf[:n]), name)
	}
	if sums.Len() == 0 || !bytes.Equal(total.Sum(nil), digest) {
		return "", errors.New("transfer content differs from the built kit")
	}
	return sums.String(), nil
}
