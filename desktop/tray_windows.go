package main

import (
	"context"
	"errors"
	"runtime"
	"sync/atomic"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/branding"
	"golang.org/x/sys/windows"
)

// The notification window is separate from the WebView and has no network,
// SCM or VPN methods. A closed notification area never hides the main app.
type trayAction uint8

const (
	trayNone trayAction = iota
	trayShow
	trayHide
	trayExit
	trayMenu
	trayLogin
	trayConnect
	trayDisconnect
	trayDevices
	traySettings
	trayMonitor
	trayVersions
	trayChooseExit
	trayClearExit
	trayLogout
	trayConnections
	trayFiles
	trayAccountSwitch
	trayKeyLogin
)

const (
	notifyMessage = 0x8001
	trayEvent     = 0x8002
	trayStop      = 0x8003
	trayRestore   = 0x8004
	trayClose     = 0x8005
	trayID        = 1
	wmClose       = 0x10
	wmCancelMode  = 0x1f
	wmContextMenu = 0x7b
	ninSelect     = 0x400
	ninKeySelect  = 0x401
)

func selection(v uintptr) trayAction {
	if v>>16&0xffff != trayID {
		return trayNone
	}
	switch uint16(v) {
	case ninSelect, ninKeySelect:
		return trayShow
	case wmContextMenu:
		return trayMenu
	}
	return trayNone
}

type windowClass struct {
	Size, Style                   uint32
	Proc                          uintptr
	ExtraClass, ExtraWindow       int32
	Instance, Icon, Cursor, Brush uintptr
	Menu, Name                    *uint16
	SmallIcon                     uintptr
}
type point struct{ X, Y int32 }
type windowMessage struct {
	Hwnd    uintptr
	ID      uint32
	W, L    uintptr
	Time    uint32
	Pt      point
	Private uint32
}

type notifyData struct {
	Size               uint32
	Hwnd               uintptr
	ID, Flags, Message uint32
	Icon               uintptr
	Tip                [128]uint16
	State, StateMask   uint32
	Info               [256]uint16
	Version            uint32
	Title              [64]uint16
	InfoFlags          uint32
	Guid               windows.GUID
	BalloonIcon        uintptr
}

var (
	user32         = windows.NewLazySystemDLL("user32.dll")
	getModule      = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW")
	notify         = windows.NewLazySystemDLL("shell32.dll").NewProc("Shell_NotifyIconW")
	freeIcon       = user32.NewProc("DestroyIcon")
	newClass       = user32.NewProc("RegisterClassExW")
	freeClass      = user32.NewProc("UnregisterClassW")
	newWindow      = user32.NewProc("CreateWindowExW")
	freeWindow     = user32.NewProc("DestroyWindow")
	post           = user32.NewProc("PostMessageW")
	getMessage     = user32.NewProc("GetMessageW")
	dispatch       = user32.NewProc("DispatchMessageW")
	defProc        = user32.NewProc("DefWindowProcW")
	registerMsg    = user32.NewProc("RegisterWindowMessageW")
	createMenu     = user32.NewProc("CreatePopupMenu")
	appendMenu     = user32.NewProc("AppendMenuW")
	destroyMenu    = user32.NewProc("DestroyMenu")
	activate       = user32.NewProc("SetForegroundWindow")
	trackMenu      = user32.NewProc("TrackPopupMenu")
	getCursor      = user32.NewProc("GetCursorPos")
	taskbarCreated atomic.Uint32
	trayProc       = windows.NewCallback(notificationProc)
)

func notificationProc(hwnd, msg, w, l uintptr) uintptr {
	switch msg {
	case notifyMessage:
		post.Call(hwnd, trayEvent, w, l)
		return 0
	case wmClose:
		// A request to close the client is not proof that it has exited.
		// Keep the icon available until Wails actually starts shutdown.
		post.Call(hwnd, trayClose, 0, 0)
		return 0
	}
	if id := taskbarCreated.Load(); id != 0 && msg == uintptr(id) {
		post.Call(hwnd, trayRestore, 0, 0)
		return 0
	}
	r, _, _ := defProc.Call(hwnd, msg, w, l)
	return r
}

// Pass a PNG image from the same ICO that is linked into the signed
// installer and executable. Windows decodes the in-memory resource. No disk
// lookup, icon association, third-party DLL or URL is consulted.
func nativeIcon(size int) uintptr {
	if size < 16 || size > 256 {
		size = 32
	}
	data := branding.PNG(size)
	if len(data) == 0 {
		return 0
	}
	h, _, _ := user32.NewProc("CreateIconFromResourceEx").Call(uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 1, 0x30000, uintptr(size), uintptr(size), 0)
	runtime.KeepAlive(data)
	return h
}

func popup(hwnd uintptr, items []menuItem) trayAction {
	menu, _, _ := createMenu.Call()
	if menu == 0 {
		return trayNone
	}
	defer destroyMenu.Call(menu)
	for _, item := range items {
		title, err := windows.UTF16PtrFromString(item.label)
		if err != nil {
			return trayNone
		}
		var flags uintptr
		if item.act == trayNone {
			flags = 1 // MF_GRAYED
			if item.label == "" {
				flags = 0x800 // MF_SEPARATOR
			}
		}
		ok, _, _ := appendMenu.Call(menu, flags, uintptr(item.act), uintptr(unsafe.Pointer(title)))
		if ok == 0 {
			return trayNone
		}
	}
	var p point
	if ok, _, _ := getCursor.Call(uintptr(unsafe.Pointer(&p))); ok == 0 {
		return trayNone
	}
	if ok, _, _ := activate.Call(hwnd); ok == 0 {
		return trayNone
	}
	id, _, _ := trackMenu.Call(menu, 0x182, uintptr(p.X), uintptr(p.Y), 0, hwnd, 0)
	post.Call(hwnd, 0, 0, 0)
	return chosenMenuItem(items, id)
}

func (n *notifyData) apply(which uintptr) bool {
	r, _, _ := notify.Call(which, uintptr(unsafe.Pointer(n)))
	return r != 0
}
func (n *notifyData) add() bool {
	if !n.apply(0) {
		return false
	}
	n.Version = 4
	if !n.apply(4) {
		n.apply(2)
		return false
	}
	return true
}

var errTray = errors.New("notification area unavailable")

// Pump only on the creating thread. This top-level, never shown window also
// receives the shell's TaskbarCreated broadcast after an Explorer restart.
func runTray(ctx context.Context, send func(trayAction), attach func(*notifyData) bool, detach func(*notifyData), owner ...*Desktop) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	h, _, _ := getModule.Call(0)
	name, err := windows.UTF16PtrFromString("TailnetObserverDesktopNotifications")
	if err != nil || h == 0 {
		return errTray
	}
	msg, err := windows.UTF16PtrFromString("TaskbarCreated")
	if err != nil {
		return errTray
	}
	id, _, _ := registerMsg.Call(uintptr(unsafe.Pointer(msg)))
	if id == 0 {
		return errTray
	}
	taskbarCreated.Store(uint32(id))
	class := windowClass{Proc: trayProc, Instance: h, Name: name}
	class.Size = uint32(unsafe.Sizeof(class))
	atom, _, _ := newClass.Call(uintptr(unsafe.Pointer(&class)))
	if atom == 0 {
		return errTray
	}
	defer freeClass.Call(atom, h)
	hwnd, _, _ := newWindow.Call(0x80, atom, 0, 0x80000000, 0, 0, 0, 0, 0, 0, h, 0)
	if hwnd == 0 {
		return errTray
	}
	defer freeWindow.Call(hwnd)
	size, _, _ := user32.NewProc("GetSystemMetrics").Call(49) // SM_CXSMICON
	icon := nativeIcon(int(size))
	if icon == 0 {
		return errTray
	}
	defer freeIcon.Call(icon)
	data := notifyData{Hwnd: hwnd, ID: trayID, Flags: 0x87, Message: notifyMessage, Icon: icon}
	data.Size = uint32(unsafe.Sizeof(data))
	label, err := windows.UTF16FromString("Tailnet Observer · 右键打开本机菜单")
	if err != nil {
		return errTray
	}
	copy(data.Tip[:], label)
	if !attach(&data) {
		return errTray
	}
	defer detach(&data)
	stopped := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(stopped)
		post.Call(hwnd, wmCancelMode, 0, 0)
		post.Call(hwnd, trayStop, 0, 0)
	})
	defer func() {
		if !stop() {
			<-stopped
		}
	}()
	requested := false
	for ctx.Err() == nil {
		var m windowMessage
		ok, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ok) <= 0 {
			return errTray
		}
		if m.Hwnd == hwnd {
			switch m.ID {
			case trayStop:
				return nil
			case trayClose:
				if len(owner) != 1 || owner[0] == nil {
					return nil
				}
				if !requested && ctx.Err() == nil {
					requested = true
					send(trayExit)
				}
				continue
			case trayRestore:
				if !attach(&data) {
					return errTray
				}
				continue
			case trayEvent:
				a := selection(m.L)
				if a == trayMenu {
					var d *Desktop
					if len(owner) == 1 {
						d = owner[0]
					}
					a = popup(hwnd, d.trayItems())
					if a == trayNone {
						data.apply(3)
					}
				}
				if a != trayNone && ctx.Err() == nil {
					send(a)
				}
				continue
			}
		}
		dispatch.Call(uintptr(unsafe.Pointer(&m)))
	}
	return nil
}

// The single-instance lock lives as long as the WebView. Even if the
// notification area fails, a later launch must still reveal this window.
func withoutTray(ctx context.Context, raise <-chan struct{}, show func()) {
	for ctx.Err() == nil {
		show()
		select {
		case <-ctx.Done():
			return
		case _, ok := <-raise:
			if !ok {
				return
			}
		}
	}
}
