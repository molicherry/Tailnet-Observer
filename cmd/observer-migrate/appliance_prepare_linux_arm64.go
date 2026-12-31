package main

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/busyboxfull"
	"golang.org/x/sys/unix"
)

const bbStage = "/opt/.observer-busybox.stage"

// An administrator verifies the *outer* archive digest before executing
// the operator. Its build-time pin authenticates the inner kit, including
// when the 25j offline directory is already present.
func bbPrepare(ctx context.Context, out io.Writer) error {
	exe, e := os.Executable()
	if e != nil || exe != bbStage+"/observer-migrate" || safeDir(bbStage, true) != nil || !digest.MatchString(busyBoxManifest) {
		return errBBPlatform
	}
	s, x := os.Lstat(exe)
	me, y := os.Stat("/proc/self/exe")
	if x != nil || y != nil || !trusted(s, false) || s.Mode().Perm() != 0700 || !os.SameFile(s, me) {
		return errBBPlatform
	}
	p := bbInstall{stage: bbStage, root: bbRoot, kit: kitDir, control: bbControl, kitStage: busyboxfull.Stage, pin: busyBoxManifest}
	if e = p.prepare(ctx); e != nil {
		return e
	}
	_, e = fmt.Fprintln(out, "BusyBox Full prepared. No VPN, startup or reporting changes. Read BUSYBOX.md and run", bbOperator, "plan --preserve")
	return e
}

type bbInstall struct{ stage, root, kit, control, kitStage, pin string }

func (i bbInstall) prepare(ctx context.Context) error {
	if !digest.MatchString(i.pin) || safeDir(i.stage, true) != nil || !bbMissing(i.root) || !bbMissing(i.kitStage) {
		return errKit
	}
	for _, path := range []string{i.root, i.control, i.kit, i.kitStage} {
		if safeDir(filepath.Dir(path), false) != nil {
			return errFile
		}
	}
	if !bbMissing(i.control) {
		return errConflict
	}
	raw, e := readFile(i.stage+"/SHA256SUMS", false, 1024)
	if e != nil {
		return errKit
	}
	var want strings.Builder
	for _, name := range []string{busyboxfull.Archive, "observer-migrate", "BUSYBOX.md"} {
		sum, e := fileHash(ctx, i.stage+"/"+name, name == "observer-migrate")
		if e != nil {
			return errKit
		}
		fmt.Fprintln(&want, sum, " "+name)
	}
	if !bytes.Equal(raw, []byte(want.String())) {
		return errKit
	}
	if bbMissing(i.kit) {
		if e = i.installCore(ctx); e != nil {
			return e
		}
	}
	if bbVerifyTree(ctx, i.kit, i.pin) != nil {
		return errKit
	}
	tmp := i.root + ".stage"
	if bbPrivateDir(tmp) != nil {
		return errFile
	}
	for _, item := range []struct {
		path, name string
		mode       fs.FileMode
	}{
		{i.stage + "/observer-migrate", "observer-migrate", 0700},
		{i.stage + "/BUSYBOX.md", "BUSYBOX.md", 0644},
		{i.kit + "/bin/observer-agent-full", "observer-agent-full", 0755},
	} {
		if e = bbCopy(ctx, item.path, tmp+"/"+item.name, item.mode); e != nil {
			return e
		}
	}
	if bbCheckKit(ctx, i.kit, tmp+"/observer-agent-full", i.pin) != nil {
		return errKit
	}
	if bbPrivateDir(i.control) != nil || persistentDir(i.control) != nil {
		return errPersistent
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if os.Chmod(tmp, 0755) != nil || syncDir(tmp) != nil || bbPublish(tmp, i.root) != nil {
		return errFile
	}
	return bbCheckKit(ctx, i.kit, i.root+"/observer-agent-full", i.pin)
}

func bbPublish(from, to string) error {
	if filepath.Dir(from) != filepath.Dir(to) || safeDir(from, false) != nil ||
		unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE) != nil || syncDir(filepath.Dir(to)) != nil {
		return errFile
	}
	return nil
}

func bbCopy(ctx context.Context, src, dst string, mode fs.FileMode) error {
	if safeDir(filepath.Dir(dst), true) != nil {
		return errFile
	}
	f, e := regular(src, false, binaryLimit)
	if e != nil {
		return e
	}
	err := bbStream(ctx, f, dst, mode)
	if closeFile(f) != nil || err != nil {
		return errFile
	}
	want, e1 := fileHash(ctx, src, false)
	got, e2 := fileHash(ctx, dst, false)
	if e1 != nil || e2 != nil || want != got {
		return errFile
	}
	return nil
}

type bbContextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r bbContextReader) Read(b []byte) (int, error) {
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	return r.r.Read(b)
}

func bbStream(ctx context.Context, src io.Reader, dst string, mode fs.FileMode) error {
	f, e := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY|unix.O_NOFOLLOW, 0600)
	if e != nil {
		return errFile
	}
	n, e := io.Copy(f, io.LimitReader(bbContextReader{ctx, src}, binaryLimit+1))
	if e != nil || n <= 0 || n > binaryLimit || f.Chmod(mode) != nil || f.Sync() != nil {
		return errors.Join(errFile, closeFile(f))
	}
	return closeFile(f)
}

func (i bbInstall) installCore(ctx context.Context) (err error) {
	f, e := regular(i.stage+"/"+busyboxfull.Archive, false, binaryLimit)
	if e != nil {
		return errKit
	}
	defer func() { err = errors.Join(err, closeFile(f)) }()
	st, e := f.Stat()
	if e != nil {
		return errKit
	}
	z, e := zip.NewReader(f, st.Size())
	names := append(busyboxfull.Files(), busyboxfull.Manifest)
	if e != nil || len(z.File) != len(names) {
		return errKit
	}
	for j, name := range names {
		m := z.File[j]
		if m.Name != name || !m.Mode().IsRegular() || m.UncompressedSize64 == 0 || m.UncompressedSize64 > 128<<20 {
			return errKit
		}
	}
	if busyboxfull.Verify(ctx, z, func(_ string, _ fs.FileInfo) bool { return true }) != nil {
		return errKit
	}
	data, e := fs.ReadFile(z, busyboxfull.Manifest)
	if e != nil || hash(data) != i.pin {
		return errKit
	}
	for _, dir := range []string{i.kitStage, i.kitStage + "/bin", i.kitStage + "/licenses"} {
		if e = bbPrivateDir(dir); e != nil {
			return e
		}
	}
	for j, name := range names {
		mode := fs.FileMode(0600)
		if strings.HasPrefix(name, "bin/") {
			mode = 0700
		}
		r, e := z.File[j].Open()
		if e != nil {
			return errKit
		}
		e = bbStream(ctx, r, filepath.Join(i.kitStage, name), mode)
		if r.Close() != nil || e != nil {
			return errKit
		}
	}
	for _, dir := range []string{i.kitStage + "/bin", i.kitStage + "/licenses", i.kitStage} {
		if syncDir(dir) != nil {
			return errFile
		}
	}
	if bbVerifyTree(ctx, i.kitStage, i.pin) != nil {
		return errKit
	}
	return bbPublish(i.kitStage, i.kit)
}
