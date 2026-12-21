package winsetup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

// A new Full directory admits desktop users for read and execution only.
// The staging directory, Recovery and its journal are private to admins and
// SYSTEM. No ACL is reset on an existing path.
func newDir(ctx context.Context, path string, desktop bool) error {
	if windowsfull.TrialLocation(ctx, filepath.Dir(path), true) != "present" || windowsfull.TrialLocation(ctx, path, true) != "missing" {
		return errPackage
	}
	acl := "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	if desktop {
		acl += "(A;OICI;0x1200a9;;;BU)"
	}
	sd, err := windows.SecurityDescriptorFromString(acl)
	if err != nil {
		return err
	}
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	return windows.CreateDirectory(ptr, &sa)
}

func moveNew(src, dst string) error {
	from, e1 := windows.UTF16PtrFromString(src)
	to, e2 := windows.UTF16PtrFromString(dst)
	if e1 != nil || e2 != nil {
		return errPackage
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH)
}

type makeDirectory func(context.Context, string, bool) error

// Windows path-based FileInfo may look up the file ID lazily. Capture
// the ID from an actual handle before a rename makes the old path stale.
func directoryID(path string) (os.FileInfo, error) {
	fi, err := os.Lstat(path)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return nil, errPackage
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	id, err := f.Stat()
	if errors.Join(err, f.Close()) != nil || !os.SameFile(fi, id) {
		return nil, errPackage
	}
	return id, nil
}

// Publish whole directories on the same volume. Compensate only moves made
// by this call, and never recursively remove anything at an installed path.
func publish(ctx context.Context, stage string, p windowsfull.TrialPaths, mkdir makeDirectory) (err error) {
	type move struct {
		src, dest string
		own       os.FileInfo
	}
	var moved []move
	defer func() {
		if err == nil {
			return
		}
		for i := len(moved) - 1; i >= 0; i-- {
			m := moved[i]
			if fi, e := directoryID(m.dest); e != nil || !os.SameFile(m.own, fi) {
				err = errors.Join(err, errPackage)
				continue
			}
			err = errors.Join(err, moveNew(m.dest, m.src))
		}
	}()
	for _, item := range []move{
		{src: filepath.Join(stage, "Full"), dest: p.FullDir},
		{src: filepath.Join(stage, "Recovery"), dest: filepath.Dir(p.Recovery)},
	} {
		fi, e := directoryID(item.src)
		if e != nil || ctx.Err() != nil {
			return errPackage
		}
		item.own = fi
		if err := moveNew(item.src, item.dest); err != nil {
			return err
		}
		moved = append(moved, item)
	}
	return mkdir(ctx, p.Private, false)
}

func stageFiles(ctx context.Context, payload fs.FS, root string, selected route, keys Keys, mkdir makeDirectory) error {
	if !keys.supports(selected) {
		return errPackage
	}
	parts := []string{"Full", "Recovery"}
	switch selected {
	case clean:
		parts = []string{"Clean"}
		keys.Migration = ""
	case preserve:
		keys.Installer = ""
	default:
		return errPackage
	}
	for _, name := range parts {
		part, err := fs.Sub(payload, name)
		if err != nil {
			return errPackage
		}
		dir := filepath.Join(root, name)
		if err := mkdir(ctx, dir, name == "Full"); err != nil {
			return err
		}
		if err := CopyPart(ctx, part, dir); err != nil {
			return err
		}
	}
	return CheckPayload(ctx, root, keys)
}

func withStage(ctx context.Context, programs string, use func(string) error) (err error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	path := filepath.Join(programs, ".observer-setup-"+hex.EncodeToString(random[:]))
	if err := newDir(ctx, path, false); err != nil {
		return err
	}
	fi, err := directoryID(path)
	if err != nil {
		return errPackage
	}
	defer func() {
		after, e := directoryID(path)
		if e != nil || !os.SameFile(fi, after) || filepath.Dir(path) != programs {
			err = errors.Join(err, errPackage)
			return
		}
		err = errors.Join(err, os.RemoveAll(path))
	}()
	return use(path)
}
