// Command packruntime creates the private kit from the repository root.
// Windows ZIP writers normally lose the Unix execute bit on the Linux Lite binary.
package main

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

var members = [...]string{
	"observer-server", "observer-lite.exe", "observer-server.service", "observer-agent-lite.service",
	"install-server.sh", "start-lite-auto.ps1", "register-lite-task.ps1", "SYSTEMD.md", "PRIVATE-RUNTIME.md", "TUNNEL.md", "SHA256SUMS",
}

func main() {
	if err := pack("build"); err != nil {
		fmt.Fprintln(os.Stderr, "pack private kit:", err)
		os.Exit(1)
	}
}

func pack(build string) (err error) {
	dir := filepath.Join(build, "private-runtime")
	for _, path := range []string{build, dir} {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() {
			return errors.New("expected local build and private-runtime directories")
		}
	}
	f, err := os.CreateTemp(build, ".private-kit-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary archive: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(f.Name()))
		}
	}()
	z := zip.NewWriter(f)
	// Never enumerate the build directory. Only these release files may leave it.
	for _, name := range members {
		if e := addFile(z, dir, name); e != nil {
			err = fmt.Errorf("package %s: %w", name, e)
			break
		}
	}
	if err = errors.Join(err, z.Close(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(build, "observer-private-runtime.zip"))
}

func addFile(z *zip.Writer, dir, name string) (err error) {
	path := filepath.Join(dir, name)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("expected a nonempty regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		return errors.New("file changed before packaging")
	}
	h := zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)}
	h.SetMode(0644)
	if name == "observer-server" {
		h.SetMode(0755)
	}
	w, err := z.CreateHeader(&h)
	if err != nil {
		return err
	}
	n, err := io.Copy(w, f)
	if err == nil && n != info.Size() {
		return errors.New("file changed while packaging")
	}
	return err
}
