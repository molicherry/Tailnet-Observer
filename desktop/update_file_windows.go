package main

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"unsafe"

	cu "github.com/molicherry/Tailnet-Observer/internal/clientupdate"
	"github.com/molicherry/Tailnet-Observer/internal/release"
	"golang.org/x/sys/windows"
)

const internetZone = "[ZoneTransfer]\r\nZoneId=3\r\n"

func privateUpdateDir(ctx context.Context, base string) (dir string, err error) {
	parent, e := lockDirectory(ctx, base)
	if e != nil {
		return "", cu.ErrLocal
	}
	defer func() { err = errors.Join(err, parent.close()) }()
	dir = filepath.Join(base, "Observer-Update-"+rand.Text())
	name, e := windows.UTF16PtrFromString(dir)
	if e != nil || !localPath(filepath.Join(dir, release.SetupName)) {
		return "", cu.ErrLocal
	}
	u, e := windows.GetCurrentProcessToken().GetTokenUser()
	if e != nil {
		return "", cu.ErrLocal
	}
	// User and system/admin access only. Setup may require elevation.
	sd, e := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + u.User.Sid.String() + ")")
	if e != nil {
		return "", cu.ErrLocal
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	if ctx.Err() != nil || windows.CreateDirectory(name, &sa) != nil {
		return "", cu.ErrLocal
	}
	return dir, nil
}

type progressFile struct {
	*os.File
	count *atomic.Int64
}

func (p progressFile) Write(b []byte) (int, error) {
	n, e := p.File.Write(b)
	p.count.Add(int64(n))
	if e != nil {
		return n, cu.ErrLocal
	}
	return n, nil
}

// The temporary name is not executable. Publish only after the complete
// download has been re-read against both signatures and tagged as Internet
// content. A failed transfer is deleted by its own exclusive file handle.
func stageUpdate(ctx context.Context, dir string, count *atomic.Int64, write func(cu.Image) error) (path string, err error) {
	if count == nil || write == nil || ctx.Err() != nil {
		return "", cu.ErrLocal
	}
	lock, e := lockDirectory(ctx, dir)
	if e != nil {
		return "", cu.ErrLocal
	}
	defer func() { err = errors.Join(err, lock.close()) }()
	dest := filepath.Join(dir, release.SetupName)
	temp := filepath.Join(dir, "download.part")
	if !localPath(dest) || !localPath(temp) {
		return "", cu.ErrLocal
	}
	name, e := windows.UTF16PtrFromString(temp)
	if e != nil {
		return "", cu.ErrLocal
	}
	h, e := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE|windows.DELETE, 0, nil, windows.CREATE_NEW, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		return "", cu.ErrLocal
	}
	file := os.NewFile(uintptr(h), "channel-download")
	ok := false
	defer func() {
		if !ok {
			mark := byte(1)
			if windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &mark, 1) != nil {
				err = errors.Join(err, cu.ErrLocal)
			}
		}
		err = errors.Join(err, file.Close())
	}()
	if e = write(progressFile{file, count}); e != nil {
		return "", e
	}
	if ctx.Err() != nil || !regularHandle(file) {
		return "", cu.ErrLocal
	}
	// No delete or write sharing on the regular stream. Windows applies
	// stream-specific sharing to the new, fixed Zone.Identifier stream.
	zoneName, e := windows.UTF16PtrFromString(temp + ":Zone.Identifier")
	if e != nil {
		return "", cu.ErrLocal
	}
	// This stream must tolerate DELETE on our original rename handle.
	z, e := windows.CreateFile(zoneName, windows.GENERIC_WRITE, windows.FILE_SHARE_DELETE, nil, windows.CREATE_NEW, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		return "", errors.Join(cu.ErrLocal, errors.New("cannot mark download origin"), e)
	}
	zone := os.NewFile(uintptr(z), "download origin")
	n, e := zone.WriteString(internetZone)
	if errors.Join(e, zone.Sync(), zone.Close()) != nil || n != len(internetZone) || ctx.Err() != nil {
		return "", errors.Join(cu.ErrLocal, errors.New("origin write"))
	}
	if !renameTransferFile(h, dest) {
		return "", errors.Join(cu.ErrLocal, errors.New("publish staged file"))
	}
	ok = true
	return dest, nil
}

func launchUpdate(ctx context.Context, path string, verify func(*os.File, int64) error, launch func(string) error) (err error) {
	if filepath.Base(path) != release.SetupName || verify == nil || launch == nil {
		return cu.ErrLocal
	}
	lock, e := lockDirectory(ctx, filepath.Dir(path))
	if e != nil {
		return cu.ErrLocal
	}
	defer func() { err = errors.Join(err, lock.close()) }()
	f, size, e := openSource(ctx, path)
	if e != nil {
		return cu.ErrLocal
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	zone, e := os.Open(path + ":Zone.Identifier")
	if e != nil {
		return cu.ErrLocal
	}
	defer func() { err = errors.Join(err, zone.Close()) }()
	st, e := zone.Stat()
	if e != nil || st.Size() != int64(len(internetZone)) {
		return cu.ErrLocal
	}
	buf := make([]byte, len(internetZone))
	if n, e := zone.ReadAt(buf, 0); e != nil || n != len(buf) || string(buf) != internetZone {
		return cu.ErrLocal
	}
	if e := verify(f, size); e != nil {
		return e
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return launch(path)
}

// Use the normal Windows open action. Setup performs its own signature
// verification, UAC and user consent before it can change the installation.
func openSetup(path string) error {
	var p [3]*uint16
	for i, v := range []string{"open", path, filepath.Dir(path)} {
		var e error
		if p[i], e = windows.UTF16PtrFromString(v); e != nil {
			return cu.ErrLocal
		}
	}
	if windows.ShellExecute(0, p[0], p[1], nil, p[2], windows.SW_SHOWNORMAL) != nil {
		return cu.ErrLocal
	}
	return nil
}
