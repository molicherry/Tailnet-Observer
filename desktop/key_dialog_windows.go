package main

import (
	"context"
	"runtime"
	"sync/atomic"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/joinkey"
	"golang.org/x/sys/windows"
)

const (
	joinEdit    = 711
	joinLabel   = 712
	joinHelp    = 713
	secretEntry = textEntry | 0x20 // ES_PASSWORD
)

type keyDialog struct {
	ctx     context.Context
	skin    dialogSkin
	input   []byte
	invalid bool
}

var (
	activeKeyDialog atomic.Pointer[keyDialog]
	keyProcedure    = windows.NewCallback(joinKeyProc)
)

func keyTemplate() dialogTemplate {
	b := newTemplate("Tailnet Observer · 加入网络")
	b.heading("使用入网密钥", "仅用于本机首次加入 Tailscale 网络，不保存密钥。")
	b.item(nativeLabel, joinLabel, drawLabel, "设备入网密钥（Auth Key）")
	b.item(nativeEdit, joinEdit, secretEntry, "")
	b.item(nativeLabel, joinHelp, drawLabel, "请勿填写管理 API 令牌或 Observer 采集凭据。")
	b.item(nativeButton, 2, drawButton, "取消")
	b.item(nativeButton, 1, drawButton, "提交入网请求")
	return b
}

func (d *keyDialog) layout(hwnd uintptr) bool {
	s := &d.skin
	if !s.init(hwnd) {
		return false
	}
	s.header(506)
	s.place(joinLabel, 24, 89, 458, 22)
	s.edit(joinEdit, 24, 118, 458)
	s.place(joinHelp, 24, 168, 458, 25)
	s.place(2, 235, 213, 92, 40)
	s.place(1, 337, 213, 145, 40)
	// One extra character distinguishes overlong input from an exact fit.
	nativeSend.Call(child(hwnd, joinEdit), 0xc5, joinkey.Limit+1, 0) // EM_SETLIMITTEXT
	s.cue(joinEdit, "Tailscale Auth Key")
	return s.size(506, 274, true)
}

func (d *keyDialog) draw(v drawItem) bool {
	s := &d.skin
	switch v.id {
	case joinLabel:
		s.line(v.dc, v.rect, s.bold, s.ink, enrollmentText(s.hwnd, joinLabel), false)
	case joinHelp:
		color := s.muted
		if d.invalid {
			color = s.alert
		}
		s.line(v.dc, v.rect, s.small, color, enrollmentText(s.hwnd, joinHelp), false)
	default:
		return false
	}
	return true
}

// Unlike ordinary forms the EDIT value is never converted to a Go string.
func asciiKey(chars []uint16) []byte {
	if len(chars) == 0 || len(chars) > joinkey.Limit {
		return nil
	}
	b := make([]byte, len(chars))
	for i, c := range chars {
		if c > 127 {
			clear(b)
			return nil
		}
		b[i] = byte(c)
	}
	if !joinkey.Valid(b) {
		clear(b)
		return nil
	}
	return b
}

func readJoinKey(h uintptr) []byte {
	var buf [joinkey.Limit + 2]uint16
	defer clear(buf[:])
	n, _, _ := enrollText.Call(h, joinEdit, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n > joinkey.Limit {
		return nil
	}
	return asciiKey(buf[:n])
}

func joinKeyProc(h, msg, w, l uintptr) uintptr {
	d := activeKeyDialog.Load()
	if d == nil {
		return 0
	}
	choice := uintptr(2)
	switch msg {
	case wmInitDialog:
		if d.layout(h) {
			return 1
		}
		choice = 0
	case wmCommand:
		id, notification := w&0xffff, w>>16
		if id == joinEdit {
			if notification == 0x100 || notification == 0x200 {
				redraw(h)
			}
			return 1
		}
		if notification != 0 || (id != 1 && id != 2) {
			return 0
		}
		if id == 1 && d.ctx.Err() == nil {
			d.input = readJoinKey(h)
			if d.input == nil {
				d.invalid = true
				setCaption(h, joinHelp, "请填写完整的 Tailscale 设备入网密钥。")
				redraw(h)
				return 1
			}
			choice = 1
		}
	case wmClose:
	case wmTimer:
		if d.ctx.Err() == nil {
			return 0
		}
	default:
		return d.skin.handle(msg, w, l, d.draw)
	}
	setCaption(h, joinEdit, "")
	nativeSend.Call(child(h, joinEdit), 0xcd, 0, 0) // EM_EMPTYUNDOBUFFER
	enrollClose.Call(h, choice)
	return 1
}

func promptJoinKey(ctx context.Context) ([]byte, bool, error) {
	h, err := activeWindow(ctx)
	if err != nil {
		return nil, false, errControl
	}
	return showJoinKey(ctx, h)
}

func showJoinKey(ctx context.Context, h windows.HWND) ([]byte, bool, error) {
	d := &keyDialog{ctx: ctx}
	if ctx.Err() != nil || !activeKeyDialog.CompareAndSwap(nil, d) {
		return nil, false, errControl
	}
	defer activeKeyDialog.Store(nil)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	instance, _, _ := getModule.Call(0)
	b := keyTemplate()
	result, _, _ := enrollBox.Call(instance, uintptr(unsafe.Pointer(&b[0])), uintptr(h), keyProcedure, 0)
	runtime.KeepAlive(b)
	if ctx.Err() != nil || (result != 1 && result != 2) || result == 1 && !joinkey.Valid(d.input) {
		clear(d.input)
		return nil, false, errControl
	}
	if result == 2 {
		clear(d.input)
		return nil, false, nil
	}
	return d.input, true, nil
}
