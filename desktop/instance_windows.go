package main

import (
	"context"
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

const desktopInstanceID = "e1457ec8-20d3-48ab-8d31-ba85bad7037c"

var (
	errInstance      = errors.New("desktop notification unavailable")
	errOlderInstance = errors.New("an earlier desktop instance is running")
)

// claimDesktop runs before Wails, the WebView, and the monitor. A second
// launch only sets an auto-reset event. It never waits for the first UI
// thread and never supplies command line data to it. A nil handle with nil
// error means that the notification was sent, not that a window is visible.
func claimDesktop(id string) (windows.Handle, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || !user.User.Sid.IsValid() {
		return 0, errInstance
	}
	sid := user.User.Sid.String()
	// Scope to the interactive session and account. The event only grants
	// notification, waiting and owner verification, never control authority.
	const access = windows.EVENT_MODIFY_STATE | windows.SYNCHRONIZE | windows.READ_CONTROL
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;;0x00120002;;;" + sid + ")")
	if err != nil {
		return 0, errInstance
	}
	var sa windows.SecurityAttributes
	sa.Length = uint32(unsafe.Sizeof(sa))
	sa.SecurityDescriptor = sd
	name, err := windows.UTF16PtrFromString("Local\\TailnetObserver.Show." + id)
	if err != nil {
		return 0, errInstance
	}
	h, err := windows.CreateEventEx(&sa, name, 0, access)
	if h == 0 {
		return 0, errInstance
	}
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		info, query := windows.GetSecurityInfo(h, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
		if query != nil {
			return 0, errors.Join(errInstance, windows.CloseHandle(h))
		}
		owner, _, e := info.Owner()
		if e != nil || owner == nil || !owner.Equals(user.User.Sid) {
			return 0, errors.Join(errInstance, windows.CloseHandle(h))
		}
		return 0, errors.Join(windows.SetEvent(h), windows.CloseHandle(h))
	}
	if err != nil {
		return 0, errors.Join(errInstance, windows.CloseHandle(h))
	}
	// Older builds have only the Wails mutex. Never enter their blocking
	// second-instance sender if one is already running in this session.
	legacy, err := windows.UTF16PtrFromString("wails-app-" + id + "sim")
	if err != nil {
		return 0, errors.Join(errInstance, windows.CloseHandle(h))
	}
	m, err := windows.OpenMutex(windows.SYNCHRONIZE, false, legacy)
	if err == nil {
		return 0, errors.Join(errOlderInstance, windows.CloseHandle(m), windows.CloseHandle(h))
	}
	if !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return 0, errors.Join(errInstance, windows.CloseHandle(h))
	}
	return h, nil
}

func requestShow(raise chan<- struct{}) {
	select {
	case raise <- struct{}{}:
	default:
	}
}

// Wait outside the UI thread. A pending notification survives startup.
// Join cancellation before returning so that it cannot touch a reused handle.
func receiveShows(ctx context.Context, h windows.Handle, raise chan<- struct{}) (err error) {
	woken := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() { woken <- windows.SetEvent(h) })
	defer func() {
		if !stop() {
			err = errors.Join(err, <-woken)
		}
	}()
	for ctx.Err() == nil {
		state, e := windows.WaitForSingleObject(h, 2000)
		if e != nil {
			return errInstance
		}
		switch state {
		case windows.WAIT_OBJECT_0:
			if ctx.Err() == nil {
				requestShow(raise)
			}
		case uint32(windows.WAIT_TIMEOUT):
			// Fallback for a failed cancellation signal.
		default:
			return errInstance
		}
	}
	return nil
}
