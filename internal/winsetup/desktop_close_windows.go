//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

var (
	errDesktopBusy    = errors.New("a verified desktop could not close normally")
	errDesktopSession = errors.New("another session or application holds the desktop")
	closeMessage      = ui.NewProc("PostMessageW")
	windowEnabled     = ui.NewProc("IsWindowEnabled")
	enumClientWindows = windows.NewCallback(scanClientWindow)
)

const (
	clientWindowClass = "wailsWindow"
	clientTrayClass   = "TailnetObserverDesktopNotifications"
)

type clientWindows struct {
	pid        uint32
	main, tray windows.HWND
	busy       bool
}

func windowClass(h windows.HWND) string {
	var buf [256]uint16
	n, err := windows.GetClassName(h, &buf[0], int32(len(buf)))
	if err != nil || n < 1 || n >= int32(len(buf)-1) {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

// Only collect HWNDs owned by the pinned process. Do not inspect other
// window titles, controls, arguments or user data.
func scanClientWindow(hwnd uintptr, data *clientWindows) uintptr {
	h := windows.HWND(hwnd)
	var pid uint32
	if _, err := windows.GetWindowThreadProcessId(h, &pid); err != nil || pid != data.pid {
		return 1
	}
	switch windowClass(h) {
	case clientWindowClass:
		enabled, _, _ := windowEnabled.Call(hwnd)
		if data.main != 0 || enabled == 0 {
			data.busy = true
		}
		data.main = h
	case clientTrayClass:
		if data.tray != 0 {
			data.busy = true
		}
		data.tray = h
	default:
		// An open native dialog (file picker, transfer, approval, etc.)
		// must be resolved by its owner. Never answer it here.
		if windows.IsWindowVisible(h) {
			data.busy = true
		}
	}
	return 1
}

func clientWindowPair(pid uint32) (clientWindows, error) {
	w := clientWindows{pid: pid}
	if pid == 0 || windows.EnumWindows(enumClientWindows, unsafe.Pointer(&w)) != nil || w.busy || w.main == 0 {
		return w, errDesktopBusy
	}
	return w, nil
}

func isLiveClient(process windows.Handle) bool {
	v, e := windows.WaitForSingleObject(process, 0)
	return e == nil && v == uint32(windows.WAIT_TIMEOUT)
}

func sameInteractiveUser(process windows.Handle, pid uint32) (ok bool) {
	var sid, mine uint32
	if pid == 0 || windows.ProcessIdToSessionId(pid, &sid) != nil || sid == 0 ||
		windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &mine) != nil || sid != mine {
		return false
	}
	var token windows.Token
	if windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token) != nil {
		return false
	}
	user, e1 := token.GetTokenUser()
	self, e2 := windows.GetCurrentProcessToken().GetTokenUser()
	var elevated, size uint32
	e3 := windows.GetTokenInformation(token, windows.TokenElevation, (*byte)(unsafe.Pointer(&elevated)), 4, &size)
	return token.Close() == nil && e1 == nil && e2 == nil && e3 == nil && size == 4 && elevated == 0 && user.User.Sid.Equals(self.User.Sid)
}

// The snapshot name is only a filter. Keep the exact process handle open
// through exit. Only SYNCHRONIZE and query rights are needed.
func clientProcess(ctx context.Context, path string) (pid uint32, process windows.Handle, err error) {
	pid, process, err = matchingClient(ctx, path, false)
	if err == nil && pid == 0 {
		return 0, 0, errDesktopSession
	}
	return pid, process, err
}

func matchingClient(ctx context.Context, path string, strict bool) (pid uint32, process windows.Handle, err error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, 0, errDesktopSession
	}
	defer func() {
		err = errors.Join(err, windows.CloseHandle(snap))
		if err != nil && process != 0 {
			err = errors.Join(err, windows.CloseHandle(process))
			process = 0
		}
	}()
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Process32First(snap, &entry); err == nil; err = windows.Process32Next(snap, &entry) {
		if ctx.Err() != nil {
			return pid, process, ctx.Err()
		}
		if !strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), filepath.Base(path)) {
			continue
		}
		h, e := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, entry.ProcessID)
		if e != nil {
			return pid, process, errDesktopSession
		}
		var buf [32768]uint16
		n := uint32(len(buf))
		if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil || n == 0 || n >= uint32(len(buf)) {
			return pid, process, errors.Join(errDesktopSession, windows.CloseHandle(h))
		}
		if !strings.EqualFold(windows.UTF16ToString(buf[:n]), path) {
			if windows.CloseHandle(h) != nil || strict {
				return pid, process, errDesktopSession
			}
			continue
		}
		if process != 0 || !sameInteractiveUser(h, entry.ProcessID) || !isLiveClient(h) {
			return pid, process, errors.Join(errDesktopSession, windows.CloseHandle(h))
		}
		pid, process = entry.ProcessID, h
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return pid, process, errDesktopSession
	}
	return pid, process, nil
}

func askWindowToClose(ctx context.Context, h windows.HWND, pid uint32, class string, process windows.Handle) error {
	var found uint32
	if _, err := windows.GetWindowThreadProcessId(h, &found); err != nil || pid == 0 || found != pid ||
		windowClass(h) != class || !isLiveClient(process) || ctx.Err() != nil {
		return errDesktopBusy
	}
	ok, _, _ := closeMessage.Call(uintptr(h), 0x10, 0, 0) // WM_CLOSE, never a command or a forced shutdown
	if ok == 0 {
		return errDesktopBusy
	}
	return nil
}

func waitClient(ctx context.Context, ready func() bool) error {
	tick := time.NewTicker(70 * time.Millisecond)
	defer tick.Stop()
	for ctx.Err() == nil {
		if ready() {
			return nil
		}
		select {
		case <-ctx.Done():
			return errDesktopBusy
		case <-tick.C:
		}
	}
	return errDesktopBusy
}

// 22e/23a hide the WebView while their notification window exists.
// Closing the notification window first detaches it; WM_CLOSE on the main
// window then follows Wails' normal shutdown, including the user's collector.
func requestClientExit(ctx context.Context, pid uint32, h windows.Handle) error {
	w, err := clientWindowPair(pid)
	if err != nil {
		return err
	}
	if w.tray != 0 {
		if askWindowToClose(ctx, w.tray, pid, clientTrayClass, h) != nil ||
			waitClient(ctx, func() bool { return !windows.IsWindow(w.tray) }) != nil {
			return errDesktopBusy
		}
	}
	if v, e := windows.WaitForSingleObject(h, 0); e == nil && v == windows.WAIT_OBJECT_0 {
		return nil
	}
	again, err := clientWindowPair(pid)
	if err != nil || again.main != w.main || again.tray != 0 {
		return errDesktopBusy
	}
	if askWindowToClose(ctx, w.main, pid, clientWindowClass, h) != nil {
		return errDesktopBusy
	}
	return waitClient(ctx, func() bool {
		v, e := windows.WaitForSingleObject(h, 0)
		return e == nil && v == windows.WAIT_OBJECT_0
	})
}

func exitPinnedClient(ctx context.Context, dir, revision string) (err error) {
	p, e := windowsfull.LocalTrialPaths()
	if e != nil || dir != (desktopHost{paths: p}).directory() || !p.RunningFull(ctx) {
		return errDesktopSession
	}
	var lock windowsfull.TrialLock
	defer func() { err = errors.Join(err, lock.Close()) }()
	have, e := lock.PinPreviousDesktop(ctx, dir)
	if e != nil || have != revision {
		return errDesktopSession
	}
	return exitDesktopProcess(ctx, dir)
}

func exitDesktopProcess(ctx context.Context, dir string) (err error) {
	pid, h, e := clientProcess(ctx, filepath.Join(dir, desktopExe))
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, windows.CloseHandle(h)) }()
	return requestClientExit(ctx, pid, h)
}

func closePriorDesktop(parent context.Context, dir, revision string) error {
	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	defer cancel()
	if err := exitPinnedClient(ctx, dir, revision); err != nil {
		return err
	}
	return waitClient(ctx, func() bool { return idleDesktop(dir) == nil })
}
