//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"fmt"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

var (
	openCleanDB      = ownerMSI.NewProc("MsiOpenDatabaseW")
	openCleanView    = ownerMSI.NewProc("MsiDatabaseOpenViewW")
	executeCleanView = ownerMSI.NewProc("MsiViewExecute")
	fetchCleanRow    = ownerMSI.NewProc("MsiViewFetch")
	readCleanStream  = ownerMSI.NewProc("MsiRecordReadStream")
)

// Use only read-only database APIs. Never open an install session, run a
// custom action, request repair or let Windows Installer change a service.
// The caller pins the signed MSI throughout, including cabinet readback.
func readCleanCabinet(ctx context.Context, path, dest string) (err error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for _, p := range []*windows.LazyProc{openCleanDB, openCleanView, executeCleanView, fetchCleanRow, readCleanStream, closeMSI} {
		if p.Find() != nil {
			return errPackage
		}
	}
	pathW, e1 := windows.UTF16PtrFromString(path)
	sql, e2 := windows.UTF16PtrFromString("SELECT `Data` FROM `_Streams` WHERE `Name`='payload.cab'")
	if e1 != nil || e2 != nil || ctx.Err() != nil {
		return errPackage
	}
	closeHandle := func(h uint32) {
		if rc, _, _ := closeMSI.Call(uintptr(h)); rc != 0 {
			err = errPackage
		}
	}
	var db, view, row uint32
	if rc, _, _ := openCleanDB.Call(uintptr(unsafe.Pointer(pathW)), 0, uintptr(unsafe.Pointer(&db))); rc != 0 {
		return errPackage
	}
	defer closeHandle(db)
	if rc, _, _ := openCleanView.Call(uintptr(db), uintptr(unsafe.Pointer(sql)), uintptr(unsafe.Pointer(&view))); rc != 0 {
		return errPackage
	}
	defer closeHandle(view)
	if rc, _, _ := executeCleanView.Call(uintptr(view), 0); rc != 0 {
		return errPackage
	}
	if rc, _, _ := fetchCleanRow.Call(uintptr(view), uintptr(unsafe.Pointer(&row))); rc != 0 {
		return errPackage
	}
	defer closeHandle(row)
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errPackage
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	var total uint64
	buf := make([]byte, 64<<10)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := uint32(len(buf))
		rc, _, _ := readCleanStream.Call(uintptr(row), 1, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
		runtime.KeepAlive(buf)
		total += uint64(n)
		if rc != 0 || n > uint32(len(buf)) || total == 0 || total > 128<<20 {
			return errPackage
		}
		if n == 0 {
			break
		}
		if count, err := f.Write(buf[:n]); err != nil || count != int(n) {
			return errPackage
		}
	}
	var extra uint32
	if rc, _, _ := fetchCleanRow.Call(uintptr(view), uintptr(unsafe.Pointer(&extra))); rc != uintptr(windows.ERROR_NO_MORE_ITEMS) {
		if rc == 0 {
			closeHandle(extra)
		}
		return errPackage
	}
	return errors.Join(ctx.Err(), f.Sync())
}

// Called only inside a new private directory. The inputs are the signed
// installer, a fixed stream and file identifiers from the original MSI plan.
// Neither a cabinet member nor a BOM entry supplies a destination path.
func extractClean(ctx context.Context, signed, stage string) (string, error) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return "", errPackage
	}
	path := filepath.Join(stage, "image.cab")
	if err := readCleanCabinet(ctx, filepath.Join(signed, windowsfull.InstallerName), path); err != nil {
		return "", err
	}
	unpack := filepath.Join(stage, "unpacked")
	if err = os.Mkdir(unpack, 0700); err != nil {
		return "", errPackage
	}
	expand := exec.CommandContext(ctx, filepath.Join(system, "expand.exe"), "image.cab", "-F:*", "unpacked")
	expand.Dir = stage
	expand.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if expand.Run() != nil {
		return "", errPackage
	}
	names := windowsfull.CleanFiles()
	entries, err := os.ReadDir(unpack)
	if err != nil || len(entries) != len(names) {
		return "", errPackage
	}
	for i, n := range names {
		id := fmt.Sprintf("F%03d", i+1)
		if ctx.Err() != nil || entries[i].Name() != id || entries[i].Type() != 0 || moveNew(filepath.Join(unpack, id), filepath.Join(unpack, n)) != nil {
			return "", errPackage
		}
	}
	return unpack, ctx.Err()
}

func (k Keys) cleanUpdateImage(ctx context.Context, signed, stage, target string) (err error) {
	var pins windowsfull.TrialLock
	defer func() { err = errors.Join(err, pins.Close()) }()
	if !k.Valid() || k.Installer == "" || pins.VerifyInstaller(ctx, signed, public(k.Installer)) != nil ||
		windowsfull.ManifestDigest(ctx, signed) != targetMSI {
		return errPair
	}
	unpack, err := extractClean(ctx, signed, stage)
	if err != nil {
		return err
	}
	id, _, _, err := windowsfull.CleanInventory(ctx, os.DirFS(unpack))
	if err != nil || id != windowsupdate.Clean {
		return errPair
	}
	// Create new files, rather than moving admin-only cabinet members directly
	// into a directory where the desktop needs read/execute access.
	return CopyPart(ctx, os.DirFS(unpack), target)
}
