package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"tailscale.com/drive"
)

// Use the system picker on its own STA. Do not publish paths to Wails,
// resolve shortcuts or add selected files to the shell's recent documents.
type fileOpenDialog struct{ methods *[27]uintptr }
type shellItem struct{ methods *[8]uintptr }

func newFilePicker(title string, folder bool) (*fileOpenDialog, error) {
	cls, e1 := windows.GUIDFromString("{DC1C5A9C-E88A-4DDE-A5A1-60F82A20AEF7}")
	iid, e2 := windows.GUIDFromString("{D57C7288-D4AD-4768-BE02-9D969532D960}")
	p, e3 := windows.UTF16PtrFromString(title)
	if e1 != nil || e2 != nil || e3 != nil {
		return nil, errControl
	}
	var dlg *fileOpenDialog
	create := windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")
	if hr, _, _ := create.Call(uintptr(unsafe.Pointer(&cls)), 0, 1, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&dlg))); hr != 0 || dlg == nil {
		return nil, errControl
	}
	self := uintptr(unsafe.Pointer(dlg))
	ready := false
	defer func() {
		if !ready {
			syscall.SyscallN(dlg.methods[2], self)
		}
	}()
	var flags uint32
	if hr, _, _ := syscall.SyscallN(dlg.methods[10], self, uintptr(unsafe.Pointer(&flags))); hr != 0 {
		return nil, errControl
	}
	flags |= 0x8 | 0x40 | 0x800 | 0x1000 | 0x100000 | 0x2000000 // fixed FS, no CWD change, links or recent entries
	if folder {
		flags |= 0x20
	}
	if hr, _, _ := syscall.SyscallN(dlg.methods[9], self, uintptr(flags)); hr != 0 {
		return nil, errControl
	}
	if hr, _, _ := syscall.SyscallN(dlg.methods[17], self, uintptr(unsafe.Pointer(p))); hr != 0 {
		return nil, errControl
	}
	ready = true
	return dlg, nil
}

// IFileDialog runs its own modal message loop. Close it from the very
// same STA when the caller expires. Never dispatch against a foreign
// window, a reused thread's stale timer or an already released COM object.
type pickerTimer struct {
	ctx     context.Context
	id      uintptr
	thread  uint32
	close   func()
	closing bool
}

var activePicker atomic.Pointer[pickerTimer]
var pickerCallback = windows.NewCallback(pickerTick)
var pickerKillTimer = user32.NewProc("KillTimer")

func pickerTick(_ uintptr, _ uintptr, id uintptr, _ uintptr) uintptr {
	p := activePicker.Load()
	if p != nil && p.id == id && p.thread == windows.GetCurrentThreadId() && p.ctx.Err() != nil && !p.closing {
		p.closing = true
		p.close()
	}
	return 0
}

func (d *fileOpenDialog) show(ctx context.Context, owner windows.HWND) (bool, error) {
	if ctx.Err() != nil || owner == 0 {
		return false, errControl
	}
	self := uintptr(unsafe.Pointer(d))
	id, _, _ := enrollTimer.Call(0, 0, 200, pickerCallback)
	if id == 0 {
		return false, errControl
	}
	defer pickerKillTimer.Call(0, id)
	timer := &pickerTimer{ctx: ctx, id: id, thread: windows.GetCurrentThreadId(), close: func() {
		syscall.SyscallN(d.methods[23], self, 0x80004004) // IFileDialog::Close(E_ABORT)
	}}
	if !activePicker.CompareAndSwap(nil, timer) {
		return false, errControl
	}
	defer activePicker.Store(nil)
	hr, _, _ := syscall.SyscallN(d.methods[3], self, uintptr(owner))
	if ctx.Err() != nil {
		return false, errControl
	}
	if uint32(hr) == 0x800704c7 {
		return false, nil
	}
	if hr != 0 {
		return false, errControl
	}
	return true, nil
}

func pickFileSystem(ctx context.Context, title string, folder bool) (string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	owner, err := activeWindow(ctx)
	if err != nil {
		return "", errControl
	}
	if err := windows.CoInitializeEx(0, 2|4); err != nil && !errors.Is(err, syscall.Errno(1)) {
		return "", errControl
	}
	defer windows.CoUninitialize()
	dlg, err := newFilePicker(title, folder)
	if err != nil {
		return "", errControl
	}
	self := uintptr(unsafe.Pointer(dlg))
	defer syscall.SyscallN(dlg.methods[2], self)
	ok, err := dlg.show(ctx, owner)
	if err != nil || !ok {
		return "", err
	}
	var item *shellItem
	if hr, _, _ := syscall.SyscallN(dlg.methods[20], self, uintptr(unsafe.Pointer(&item))); hr != 0 || item == nil {
		return "", errControl
	}
	selected := uintptr(unsafe.Pointer(item))
	defer syscall.SyscallN(item.methods[2], selected)
	var path *uint16
	if hr, _, _ := syscall.SyscallN(item.methods[5], selected, 0x80058000, uintptr(unsafe.Pointer(&path))); hr != 0 || path == nil {
		return "", errControl
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(path))
	v := windows.UTF16PtrToString(path)
	if v == "" || ctx.Err() != nil {
		return "", errControl
	}
	return v, nil
}

const (
	folderName = 751 + iota
	folderHint
	folderContinue
	transferMeter
	transferStatus
)

var (
	nameWindow     atomic.Pointer[shareNameDialog]
	nameProc       = windows.NewCallback(shareNameProc)
	transferWindow atomic.Pointer[transferDialog]
	transferProc   = windows.NewCallback(transferDialogProc)
)

type shareNameDialog struct {
	ctx  context.Context
	skin dialogSkin
	name string
}

func (d *shareNameDialog) template() dialogTemplate {
	b := newTemplate("Tailnet Observer · 共享目录")
	b.heading("设置共享名称", "这是其他设备看到的名称。下一步将核对目录和访问范围。")
	b.item(nativeEdit, folderName, textEntry, d.name)
	b.item(nativeLabel, folderHint, drawLabel, "")
	b.item(nativeButton, 2, drawButton, "取消")
	b.item(nativeButton, folderContinue, drawButton, "下一步")
	return b
}
func (d *shareNameDialog) validate() string {
	h := d.skin.hwnd
	name, err := drive.NormalizeShareName(enrollmentText(h, folderName))
	msg := "可用英文字母、数字、空格、下划线和英文括号，最多 48 个字符。"
	var enabled uintptr
	if err == nil && len(name) <= 48 {
		enabled = 1
		msg = "共享为  " + name
	} else {
		name = ""
	}
	enableWindow.Call(child(h, folderContinue), enabled)
	setCaption(h, folderHint, msg)
	redraw(child(h, folderHint))
	redraw(child(h, folderContinue))
	return name
}
func (d *shareNameDialog) draw(v drawItem) bool {
	if v.id == folderContinue {
		d.skin.button(v, "下一步", true)
		return true
	}
	if v.id != folderHint {
		return false
	}
	d.skin.line(v.dc, v.rect, d.skin.small, d.skin.muted, enrollmentText(d.skin.hwnd, folderHint), false)
	return true
}
func shareNameProc(h, msg, w, l uintptr) uintptr {
	d := nameWindow.Load()
	if d == nil {
		return 0
	}
	s := &d.skin
	switch msg {
	case wmInitDialog:
		if s.init(h) && s.size(552, 230, true) {
			s.header(552)
			s.edit(folderName, 24, 87, 504)
			s.cue(folderName, "例如 team_docs")
			nativeSend.Call(child(h, folderName), 0xc5, 48, 0)
			s.place(folderHint, 24, 130, 504, 28)
			s.place(2, 312, 170, 96, 42)
			s.place(folderContinue, 416, 170, 112, 42)
			d.validate()
			return 1
		}
	case wmCommand:
		if w == folderContinue && h == s.hwnd && l != 0 && l == child(h, folderContinue) && windows.HWND(h) == windows.GetForegroundWindow() && d.ctx.Err() == nil {
			if name := d.validate(); name != "" {
				d.name = name
				enrollClose.Call(h, 1)
			}
			return 1
		}
		if w&0xffff == folderName && w>>16 == 0x300 {
			d.validate()
			return 1
		}
		if w != 2 {
			return 0
		}
		enrollClose.Call(h, 2)
		return 1
	case wmTimer:
		if d.ctx.Err() == nil {
			return 0
		}
	case wmClose:
		enrollClose.Call(h, 2)
		return 1
	default:
		return s.handle(msg, w, l, d.draw)
	}
	enrollClose.Call(h, 0)
	return 1
}
func askShareName(ctx context.Context, path string) (string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	owner, err := activeWindow(ctx)
	if err != nil {
		return "", errControl
	}
	d := &shareNameDialog{ctx: ctx}
	if name, err := drive.NormalizeShareName(filepath.Base(path)); err == nil && len(name) <= 48 {
		d.name = name
	}
	if !nameWindow.CompareAndSwap(nil, d) {
		return "", errControl
	}
	defer nameWindow.Store(nil)
	instance, _, _ := getModule.Call(0)
	b := d.template()
	code, _, _ := enrollBox.Call(instance, uintptr(unsafe.Pointer(&b[0])), uintptr(owner), nameProc, 0)
	runtime.KeepAlive(b)
	if ctx.Err() != nil {
		return "", errControl
	}
	if code == 2 {
		return "", nil
	}
	if code != 1 || d.name == "" {
		return "", errControl
	}
	return d.name, nil
}

// Transfer I/O runs outside the GUI thread. The timer reads a single
// counter and never blocks on the pipe or filesystem.
type transferDialog struct {
	ctx     context.Context
	cancel  context.CancelFunc
	skin    dialogSkin
	length  int64
	current atomic.Int64
	run     func(context.Context, func(int64)) string
	result  chan string
	started bool
	done    string
}

func (d *transferDialog) template(title string) dialogTemplate {
	b := newTemplate("Tailnet Observer · Taildrop")
	b.heading(title, "请保持客户端运行。取消后会核对本次传输的结果。")
	b.item(nativeLabel, transferMeter, drawLabel, "")
	b.item(nativeLabel, transferStatus, drawLabel, "准备中")
	b.item(nativeButton, 2, drawButton, "取消传输")
	return b
}
func (d *transferDialog) draw(v drawItem) bool {
	s := &d.skin
	switch v.id {
	case transferMeter:
		s.box(v.dc, v.rect, 6, s.soft, s.soft)
		r := v.rect
		r.r = r.x + int32(float64(r.r-r.x)*float64(min(d.current.Load(), d.length))/float64(max(1, d.length)))
		if r.r > r.x {
			s.box(v.dc, r, 6, s.teal, s.teal)
		}
	case transferStatus:
		s.line(v.dc, v.rect, s.small, s.ink, enrollmentText(s.hwnd, transferStatus), false)
	default:
		return false
	}
	return true
}
func transferDialogProc(h, msg, w, l uintptr) uintptr {
	d := transferWindow.Load()
	if d == nil {
		return 0
	}
	s := &d.skin
	switch msg {
	case wmInitDialog:
		if !s.init(h) || !s.size(520, 190, true) {
			enrollClose.Call(h, 0)
			return 1
		}
		s.header(520)
		s.place(transferMeter, 24, 91, 472, 10)
		s.place(transferStatus, 24, 119, 340, 42)
		s.place(2, 370, 119, 126, 42)
		d.started = true
		go func() { d.result <- d.run(d.ctx, func(n int64) { d.current.Store(n) }) }()
		return 1
	case wmTimer:
		select {
		case d.done = <-d.result:
			enrollClose.Call(h, 1)
		default:
			label := fmt.Sprintf("%d / %d 字节", d.current.Load(), d.length)
			if d.ctx.Err() != nil {
				label = "正在结束本次传输…"
			}
			if label != enrollmentText(h, transferStatus) {
				setCaption(h, transferStatus, label)
				redraw(child(h, transferMeter))
				redraw(child(h, transferStatus))
			}
		}
		return 1
	case wmClose, wmCommand:
		if msg == wmCommand && w != 2 {
			return 0
		}
		d.cancel()
		enableWindow.Call(child(h, 2), 0)
		return 1
	default:
		return s.handle(msg, w, l, d.draw)
	}
}
func showTransfer(parent context.Context, title string, size int64, run func(context.Context, func(int64)) string) string {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	owner, err := activeWindow(parent)
	if err != nil || size < 0 || run == nil {
		return "tool-window"
	}
	ctx, cancel := transferLimit(parent)
	defer cancel()
	d := &transferDialog{ctx: ctx, cancel: cancel, length: size, run: run, result: make(chan string, 1)}
	if !transferWindow.CompareAndSwap(nil, d) {
		return "tool-window"
	}
	defer transferWindow.Store(nil)
	instance, _, _ := getModule.Call(0)
	b := d.template(title)
	code, _, _ := enrollBox.Call(instance, uintptr(unsafe.Pointer(&b[0])), uintptr(owner), transferProc, 0)
	runtime.KeepAlive(b)
	if !d.started {
		return "tool-window"
	}
	if code != 1 || d.done == "" {
		cancel()
		if d.done == "" {
			d.done = <-d.result
		}
	}
	if ctx.Err() != nil && (d.done == "receive-failed" || d.done == "drop-unknown" || d.done == "refresh") {
		return "transfer-cancelled"
	}
	return d.done
}
