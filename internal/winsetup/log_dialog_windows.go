//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"runtime"
	"sync/atomic"

	"golang.org/x/sys/windows"
)

// The log dialog has no controls or callbacks that can run the installer.
// All window calls stay on the dialog thread. A worker sends one bounded
// snapshot; the dialog releases all file locks when the worker finishes.
const (
	logDialogID  = 102
	logTitleID   = 301
	logHintID    = 302
	logBodyID    = 303
	logRefreshID = 304
	logCopyID    = 305
	logMessageID = 306
)

var (
	logProcedure = windows.NewCallback(logWindowProc)
	activeLog    atomic.Pointer[logWindow]
)

type logSource func(context.Context) diagnosticView

type logWindow struct {
	ctx      context.Context
	read     logSource
	waiting  <-chan diagnosticView
	err      error
	contrast bool
	font     uintptr
}

func (d *logWindow) start(hwnd uintptr) bool {
	if d.waiting != nil {
		return true
	}
	if d.ctx.Err() != nil || d.read == nil {
		return false
	}
	if !setControl(hwnd, logTitleID, "正在核对本机状态…", true, true) ||
		!setControl(hwnd, logHintID, "只读检查 · 不切换 VPN，不上传数据。可随时关闭。", true, true) ||
		!setControl(hwnd, logBodyID, "正在检查服务、版本、网络接口和迁移记录，请稍候。", true, true) ||
		!setControl(hwnd, logRefreshID, "重新检查(&R)", true, false) ||
		!setControl(hwnd, logCopyID, "复制全部(&C)", true, false) ||
		!setControl(hwnd, logMessageID, "不会自动保存到磁盘。", true, true) ||
		!setControl(hwnd, cancelID, "返回向导", true, true) {
		return false
	}
	reply := make(chan diagnosticView, 1)
	d.waiting = reply
	ctx, read := d.ctx, d.read
	go func() { reply <- read(ctx) }()
	return true
}

func (d *logWindow) tick(hwnd uintptr) bool {
	if d.ctx.Err() != nil {
		return false
	}
	select {
	case view := <-d.waiting:
		d.waiting = nil
		if view.text == "" || len(view.text) > 64<<10 {
			return false
		}
		if !setControl(hwnd, logBodyID, view.text, true, true) ||
			!setControl(hwnd, logTitleID, view.headline, true, true) ||
			!setControl(hwnd, logHintID, "仅保留检查结果。可复制全部，也可选择所需行按 Ctrl+C。", true, true) ||
			!setControl(hwnd, logCopyID, "复制全部(&C)", true, true) ||
			!setControl(hwnd, logRefreshID, "重新检查(&R)", true, true) {
			return false
		}
		sendControl.Call(control(hwnd, logBodyID), 0xb1, 0, 0) // EM_SETSEL
	default:
	}
	return true
}

func (d *logWindow) copyAll(hwnd uintptr) bool {
	if d.waiting != nil {
		return true
	}
	edit := control(hwnd, logBodyID)
	if edit == 0 {
		return false
	}
	setFocus.Call(edit)
	sendControl.Call(edit, 0xb1, 0, ^uintptr(0)) // EM_SETSEL
	// Never read the user's clipboard. WM_COPY has no success indicator.
	sendControl.Call(edit, 0x301, 0, 0)
	return setControl(hwnd, logMessageID, "已全选。若未复制，请按 Ctrl+C。", true, true)
}

func logWindowProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	d := activeLog.Load()
	if d == nil {
		return 0
	}
	if reply, handled := d.draw(hwnd, msg, wParam, lParam); handled {
		return reply
	}
	ok := true
	switch msg {
	case 0x110: // WM_INITDIALOG
		d.contrast = highContrast()
		d.font = dialogFont(hwnd, 13)
		if d.font != 0 {
			sendControl.Call(control(hwnd, logTitleID), 0x30, d.font, 1)
		}
		gap := uintptr(units(hwnd, box{0, 0, 6, 0}).right)
		sendControl.Call(control(hwnd, logBodyID), 0xd3, 3, gap|gap<<16) // EM_SETMARGINS
		setSetupIcon(hwnd)
		timer, _, _ := setTimer.Call(hwnd, 1, 120, 0)
		ok = timer != 0 && textControl(hwnd, "Tailnet Observer · Windows Full 诊断日志") && d.start(hwnd)
		if ok {
			setFocus.Call(control(hwnd, cancelID))
			return 0
		}
	case 0x82: // WM_NCDESTROY. The edit and title controls have closed.
		if d.font != 0 {
			if result, _, _ := deleteObject.Call(d.font); result == 0 {
				d.err = errDialog
			}
			d.font = 0
		}
		return 0
	case 0x113: // WM_TIMER
		if d.ctx.Err() == nil {
			ok = d.tick(hwnd)
			if ok {
				return 1
			}
		}
	case 0x111: // WM_COMMAND
		if wParam>>16 != 0 {
			return 0
		}
		switch wParam & 0xffff {
		case logCopyID:
			ok = d.copyAll(hwnd)
			if ok {
				return 1
			}
		case logRefreshID:
			ok = d.start(hwnd)
			if ok {
				return 1
			}
		case cancelID:
		default:
			return 0
		}
	case 0x10: // WM_CLOSE
	default:
		return 0
	}
	if !ok {
		d.err = errDialog
	}
	if closed, _, _ := endDialog.Call(hwnd, 1); closed == 0 {
		d.err = errDialog
	}
	return 1
}

func showLog(parent context.Context, read logSource) error {
	if err := parent.Err(); err != nil {
		return err
	}
	instance, _, _ := moduleHandle.Call(0)
	if instance == 0 {
		return errDialog
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	d := &logWindow{ctx: ctx, read: read}
	if !activeLog.CompareAndSwap(nil, d) {
		return errDialog
	}
	defer activeLog.Store(nil)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	result, _, _ := dialogBox.Call(instance, logDialogID, 0, logProcedure, 0)
	cancel()
	if d.waiting != nil {
		<-d.waiting
	}
	if result != 1 || d.err != nil {
		return errors.Join(errDialog, parent.Err())
	}
	return parent.Err()
}
