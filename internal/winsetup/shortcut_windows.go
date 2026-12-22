//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

// Never change a link owned by a previous MSI. Publish only the same new
// entry on both installation paths, to the pinned desktop without arguments.
func desktopShortcut(ctx context.Context, exe string) error {
	dir, err := windows.KnownFolderPath(windows.FOLDERID_CommonPrograms, 0)
	if err != nil || windowsfull.TrialLocation(ctx, dir, true) != "present" {
		return errDesktop
	}
	dst := filepath.Join(dir, "Tailnet Observer Desktop.lnk")
	switch windowsfull.TrialLocation(ctx, dst, false) {
	case "missing":
	case "present":
		// Check the recorded path and absence of arguments without
		// invoking shell resolution, following or executing this link.
		if data, e := trayFile(dst); e != nil || !knownTrayLink(data, exe, "") {
			return errDesktop
		}
		return ctx.Err()
	default:
		return errDesktop
	}
	return withStage(ctx, dir, func(stage string) error {
		public := filepath.Join(stage, "Programs")
		if newDir(ctx, public, true) != nil {
			return errDesktop
		}
		path := filepath.Join(public, "Tailnet Observer Desktop.lnk")
		if writeDesktopLink(ctx, exe, path) != nil || windowsfull.TrialLocation(ctx, path, false) != "present" {
			return errDesktop
		}
		if data, e := trayFile(path); e != nil || !knownTrayLink(data, exe, "") {
			return errDesktop
		}
		return moveNew(path, dst)
	})
}

type shellLinkW struct{ methods *[21]uintptr }
type persistFile struct{ methods *[7]uintptr }

// IShellLinkW and IPersistFile are used only on this apartment, with
// fixed interface IDs. Do not invoke a scripting shell to create shortcuts.
func writeDesktopLink(ctx context.Context, exe, dst string) (err error) {
	return writeClientLink(ctx, exe, dst, false)
}

func writeClientLink(ctx context.Context, exe, dst string, tray bool) (err error) {
	if ctx.Err() != nil || !filepath.IsAbs(exe) || filepath.Base(exe) != desktopExe || !filepath.IsAbs(dst) {
		return errDesktop
	}
	if _, e := os.Lstat(dst); !errors.Is(e, os.ErrNotExist) {
		return errDesktop
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if shellApartment() != nil {
		return errDesktop
	}
	defer windows.CoUninitialize()
	cls, e1 := windows.GUIDFromString("{00021401-0000-0000-C000-000000000046}")
	iid, e2 := windows.GUIDFromString("{000214F9-0000-0000-C000-000000000046}")
	persist, e3 := windows.GUIDFromString("{0000010b-0000-0000-C000-000000000046}")
	target, e4 := windows.UTF16PtrFromString(exe)
	cwd, e5 := windows.UTF16PtrFromString(filepath.Dir(exe))
	output, e6 := windows.UTF16PtrFromString(dst)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || e5 != nil || e6 != nil {
		return errDesktop
	}
	var link *shellLinkW
	create := windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")
	hr, _, _ := create.Call(uintptr(unsafe.Pointer(&cls)), 0, 1, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&link)))
	if hr != 0 || link == nil {
		return errDesktop
	}
	self := uintptr(unsafe.Pointer(link))
	defer syscall.SyscallN(link.methods[2], self) // IUnknown::Release
	if hr, _, _ := syscall.SyscallN(link.methods[20], self, uintptr(unsafe.Pointer(target))); hr != 0 {
		return errDesktop
	}
	if hr, _, _ := syscall.SyscallN(link.methods[9], self, uintptr(unsafe.Pointer(cwd))); hr != 0 {
		return errDesktop
	}
	if tray {
		arg, err := windows.UTF16PtrFromString("--tray")
		if err != nil {
			return errDesktop
		}
		if hr, _, _ := syscall.SyscallN(link.methods[11], self, uintptr(unsafe.Pointer(arg))); hr != 0 {
			return errDesktop
		}
		runtime.KeepAlive(arg)
	}
	var file *persistFile
	hr, _, _ = syscall.SyscallN(link.methods[0], self, uintptr(unsafe.Pointer(&persist)), uintptr(unsafe.Pointer(&file)))
	if hr != 0 || file == nil {
		return errDesktop
	}
	obj := uintptr(unsafe.Pointer(file))
	defer syscall.SyscallN(file.methods[2], obj)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if hr, _, _ := syscall.SyscallN(file.methods[6], obj, uintptr(unsafe.Pointer(output)), 1); hr != 0 {
		return errDesktop
	}
	return ctx.Err()
}
