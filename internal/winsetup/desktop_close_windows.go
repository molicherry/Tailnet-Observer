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
	probeWindow       = ui.NewProc("SendMessageTimeoutW")
	windowEnabled     = ui.NewProc("IsWindowEnabled")
	enumClientWindows = windows.NewCallback(scanClientWindow)
)

const (
	clientWindowClass = "wailsWindow"
	clientTrayClass   = "TailnetObserverDesktopNotifications"
)

type clientWindows struct {
	pid                    uint32
	main, tray             windows.HWND
	interactive, ambiguous bool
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
		data.ambiguous = data.ambiguous || data.main != 0
		data.interactive = data.interactive || enabled == 0
		data.main = h
	case clientTrayClass:
		if data.tray != 0 {
			data.ambiguous = true
		}
		data.tray = h
	default:
		// An open native dialog (file picker, transfer, approval, etc.)
		// must be resolved by its owner. Never answer it here.
		if windows.IsWindowVisible(h) {
			data.interactive = true
		}
	}
	return 1
}

func clientWindowPair(pid uint32) (clientWindows, error) {
	w := clientWindows{pid: pid}
	switch {
	case pid == 0 || windows.EnumWindows(enumClientWindows, unsafe.Pointer(&w)) != nil || w.ambiguous:
		return w, desktopChanged
	case w.interactive:
		return w, desktopInteractive
	case w.main == 0:
		return w, desktopStarting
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

func verifiedWindow(h windows.HWND, pid uint32, class string, process windows.Handle) bool {
	var found uint32
	id, e := windows.GetProcessId(process)
	_, err := windows.GetWindowThreadProcessId(h, &found)
	return e == nil && err == nil && pid != 0 && found == pid && id == pid && windowClass(h) == class && isLiveClient(process)
}

func askWindowToClose(ctx context.Context, h windows.HWND, pid uint32, class string, process windows.Handle) error {
	if !verifiedWindow(h, pid, class, process) || ctx.Err() != nil {
		return desktopChanged
	}
	ok, _, _ := closeMessage.Call(uintptr(h), 0x10, 0, 0) // WM_CLOSE, never a command or a forced shutdown
	if ok == 0 {
		return desktopChanged
	}
	return nil
}

// Legacy clients remove their icon first. Never ask them to do so if
// their main thread cannot even process a no-op. No title or UI content
// crosses the process boundary. Recheck the pair after the bounded wait.
func checkMainWindow(ctx context.Context, w clientWindows, h windows.Handle) error {
	if !verifiedWindow(w.main, w.pid, clientWindowClass, h) || ctx.Err() != nil {
		return desktopChanged
	}
	ms := int64(1200)
	if end, ok := ctx.Deadline(); ok {
		ms = min(ms, time.Until(end).Milliseconds())
	}
	if ms <= 0 {
		return desktopUnresponsive
	}
	var result uintptr
	const flags = 0x01 | 0x02 | 0x20 // SMTO_BLOCK | ABORTIFHUNG | ERRORONEXIT
	if ok, _, _ := probeWindow.Call(uintptr(w.main), 0, 0, 0, flags, uintptr(ms), uintptr(unsafe.Pointer(&result))); ok == 0 {
		return desktopUnresponsive
	}
	again, err := clientWindowPair(w.pid)
	if err != nil {
		return err
	}
	if again != w {
		return desktopChanged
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

func clientExited(h windows.Handle) bool {
	v, err := windows.WaitForSingleObject(h, 0)
	return err == nil && v == windows.WAIT_OBJECT_0
}

// Read-only diagnostic on an already verified desktop directory. Never
// test responsiveness by sending messages from the diagnostic view.
func desktopPresence(ctx context.Context, dir string) string {
	const unknown = "未能核实当前会话的桌面进程或窗口，未发送关闭请求。"
	pid, h, err := matchingClient(ctx, filepath.Join(dir, desktopExe), false)
	if err != nil {
		return unknown
	}
	if pid == 0 {
		return "未发现此目录的桌面进程。文件是否可替换将在更新时单独检查。"
	}
	w, err := clientWindowPair(pid)
	visible := w.main != 0 && windows.IsWindowVisible(w.main)
	live := isLiveClient(h)
	if windows.CloseHandle(h) != nil || !live || ctx.Err() != nil || errors.Is(err, desktopChanged) {
		return unknown
	}
	return describeDesktop(w, visible)
}

func describeDesktop(w clientWindows, visible bool) string {
	switch {
	case w.interactive:
		return "桌面进程仍在运行，存在其他可见窗口或主窗口正忙。请先处理客户端内的操作。"
	case w.main == 0 && w.tray == 0:
		return "桌面进程仍在运行，未检测到主窗口和托盘窗口。请等待启动或退出完成。"
	case w.main == 0:
		return "桌面进程和托盘窗口仍在，未检测到主窗口。"
	case w.tray == 0 && !visible:
		return "桌面进程仍在运行，主窗口已隐藏，未检测到托盘窗口。确认没有传输后可直接重试更新。"
	case w.tray == 0:
		return "桌面进程和主窗口仍在，未检测到托盘窗口。"
	case !visible:
		return "桌面进程仍在运行，主窗口已隐藏，检测到托盘窗口。"
	default:
		return "桌面进程、主窗口和托盘窗口均在。"
	}
}

// The WebView and the tray are created on different threads. During
// startup the process can own only one of them. A snapshot is not a
// request to close anything; never post to a busy or ambiguous pair.
func readyClient(ctx context.Context, pid uint32, h windows.Handle) (clientWindows, error) {
	check, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var w clientWindows
	var reason error
	var aloneSince time.Time
	err := waitClient(check, func() bool {
		if clientExited(h) {
			return true
		}
		prev := w.main
		w, reason = clientWindowPair(pid)
		if reason != nil {
			aloneSince = time.Time{}
			return errors.Is(reason, desktopChanged)
		}
		if w.tray != 0 {
			return true
		}
		// A stable single main window is supported by older clients.
		if aloneSince.IsZero() || prev != w.main {
			aloneSince = time.Now()
		}
		return time.Since(aloneSince) >= 700*time.Millisecond
	})
	if reason != nil {
		return w, reason
	}
	if err != nil {
		return w, desktopStarting
	}
	return w, nil
}

// New clients route the tray request to normal application shutdown.
// Through 24b the tray just detaches. Only that surviving, verified main
// window needs its own WM_CLOSE to exit Wails and its collector.
func requestClientExit(ctx context.Context, pid uint32, h windows.Handle) error {
	w, err := readyClient(ctx, pid, h)
	if err == nil && !clientExited(h) {
		err = checkMainWindow(ctx, w, h)
	}
	if clientExited(h) {
		return nil
	}
	if err != nil {
		return err
	}
	if w.tray != 0 {
		if err := askWindowToClose(ctx, w.tray, pid, clientTrayClass, h); err != nil {
			return err
		}
		if waitClient(ctx, func() bool { return clientExited(h) || !windows.IsWindow(w.tray) }) != nil {
			return desktopTray
		}
	}
	if clientExited(h) {
		return nil
	}
	again, err := clientWindowPair(pid)
	if errors.Is(err, desktopInteractive) {
		return err
	}
	if err == nil && again.main == w.main && again.tray == 0 {
		if err := askWindowToClose(ctx, w.main, pid, clientWindowClass, h); err != nil && windows.IsWindow(w.main) {
			return err
		}
	} else if !errors.Is(err, desktopStarting) || again.tray != 0 {
		return desktopChanged
	}
	// An app already shutting down can lose both HWNDs before the
	// second snapshot. Only the pinned process handle confirms exit.
	if waitClient(ctx, func() bool { return clientExited(h) }) == nil {
		return nil
	}
	if verifiedWindow(w.main, pid, clientWindowClass, h) {
		return desktopWindow
	}
	return desktopExiting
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
	// An already-exited desktop can leave a collector or other open
	// handle behind. Do not signal anything else. Release our pins and
	// require exclusive access to BOTH files before proceeding.
	pid, h, e := matchingClient(ctx, filepath.Join(dir, desktopExe), false)
	if e != nil || pid == 0 {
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
	return waitDesktopIdle(ctx, dir)
}
