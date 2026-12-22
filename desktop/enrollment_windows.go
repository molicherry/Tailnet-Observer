package main

import (
	"context"
	"runtime"
	"strings"
	"sync/atomic"
	"unicode/utf16"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

const (
	enrollAddress = 301
	enrollPin     = 302
	enrollRenew   = 303
	enrollHint    = 304
	enrollPinText = 305
)

var (
	enrollBox        = user32.NewProc("DialogBoxIndirectParamW")
	enrollClose      = user32.NewProc("EndDialog")
	enrollText       = user32.NewProc("GetDlgItemTextW")
	enrollSetText    = user32.NewProc("SetDlgItemTextW")
	enrollGetItem    = user32.NewProc("GetDlgItem")
	enrollCheck      = user32.NewProc("IsDlgButtonChecked")
	enrollShow       = user32.NewProc("ShowWindow")
	enrollTimer      = user32.NewProc("SetTimer")
	enrollProcedure  = windows.NewCallback(enrollmentProc)
	activeEnrollment atomic.Pointer[enrollmentDialog]
)

type enrollmentDialog struct {
	ctx       context.Context
	renewable bool
	result    windowsfull.MonitorTarget
}

// Standard DLGTEMPLATE with a system dialog font. Keep this in the desktop
// binary so both entry points use the exact same native controls without a
// form URL, scripts, a second resource DLL or text supplied by the WebView.
func enrollmentTemplate(setup, renewable bool) []uint16 {
	const (
		button  = 0x80
		edit    = 0x81
		label   = 0x82
		visible = 0x10000000
		tab     = 0x00010000
	)
	title, skip := "Observer Desktop · 配置监控", "取消(&C)"
	if setup {
		title, skip = "Windows Full 安装向导 · 配置监控", "稍后配置(&C)"
	}
	// WS_POPUP | WS_CAPTION | WS_SYSMENU | DS_CENTER | DS_SETFONT | DS_MODALFRAME
	b := []uint16{0x0840 | 0x80, 0x80c8, 0, 0, 0, 0, 0, 362, 199, 0, 0}
	text := func(s string) { b = append(b, utf16.Encode([]rune(s))...); b = append(b, 0) }
	text(title)
	b = append(b, 9)
	text("Microsoft YaHei UI")
	add := func(kind, id, x, y, w, h uint16, style uint32, s string) {
		if len(b)%2 != 0 {
			b = append(b, 0)
		}
		style |= 0x40000000 // WS_CHILD
		b = append(b, uint16(style), uint16(style>>16), 0, 0, x, y, w, h, id, 0xffff, kind)
		text(s)
		b = append(b, 0)
		b[4]++
	}
	add(label, 0xffff, 14, 11, 334, 12, visible, "Observer 服务器地址(&S)")
	add(edit, enrollAddress, 14, 26, 334, 17, visible|tab|0x00800080, "")
	add(label, enrollHint, 14, 47, 334, 23, visible, "填入面板的 Tailnet IPv4 或完整私网地址，端口默认为 8080。\r\n使用 HTTPS 时还需填写服务器的 Tailnet IP。")
	add(label, enrollPinText, 14, 74, 131, 14, 0, "HTTPS 的 Tailnet IP(&I)")
	add(edit, enrollPin, 147, 71, 201, 17, tab|0x00800080, "")
	add(label, 0xffff, 14, 96, 334, 36, visible, "提交后请在接收端的“采集器”页核对并批准。批准后自动采集节点和链路信息，按私网设置上报，默认 30 秒。隐藏到托盘可保持采集，退出会停止。")
	if renewable {
		add(button, enrollRenew, 14, 135, 334, 15, visible|tab|3, "重新申请，保留原有凭据和历史队列(&R)")
	}
	add(label, 0xffff, 0, 158, 362, 1, visible|0x10, "")
	add(button, 1, 161, 169, 98, 21, visible|tab|1, "申请并启动采集(&A)")
	add(button, 2, 265, 169, 83, 21, visible|tab, skip)
	return b
}

func enrollmentText(hwnd, id uintptr) string {
	var value [360]uint16
	n, _, _ := enrollText.Call(hwnd, id, uintptr(unsafe.Pointer(&value[0])), uintptr(len(value)))
	if n >= uintptr(len(value)-1) {
		return "\x00"
	}
	return windows.UTF16ToString(value[:n])
}

func (d *enrollmentDialog) submit(hwnd uintptr) bool {
	if d.ctx.Err() != nil {
		return false
	}
	target, ok := windowsfull.ParseMonitorTarget(enrollmentText(hwnd, enrollAddress), enrollmentText(hwnd, enrollPin))
	if !ok {
		hint, err := windows.UTF16PtrFromString("请检查地址。仅支持 Tailnet IPv4 或 HTTPS 域名与私网 IP，端口为 8080。请勿填写登录链接、路径或凭据。")
		if err == nil {
			enrollSetText.Call(hwnd, enrollHint, uintptr(unsafe.Pointer(hint)))
		}
		return false
	}
	if d.renewable {
		checked, _, _ := enrollCheck.Call(hwnd, enrollRenew)
		target.Renew = checked == 1
	}
	d.result = target
	return true
}

func enrollmentProc(hwnd, msg, w, _ uintptr) uintptr {
	d := activeEnrollment.Load()
	if d == nil {
		return 0
	}
	choice := uintptr(2)
	switch msg {
	case 0x110: // WM_INITDIALOG
		if timer, _, _ := enrollTimer.Call(hwnd, 1, 500, 0); timer != 0 {
			return 1
		}
		choice = 0
	case 0x111: // WM_COMMAND
		id, action := w&0xffff, w>>16
		if id == enrollAddress && action == 0x300 { // EN_CHANGE
			mode := uintptr(0)
			if strings.HasPrefix(strings.TrimSpace(enrollmentText(hwnd, id)), "https://") {
				mode = 5
			}
			for _, control := range []uintptr{enrollPinText, enrollPin} {
				h, _, _ := enrollGetItem.Call(hwnd, control)
				enrollShow.Call(h, mode)
			}
			if mode == 0 {
				empty := uint16(0)
				enrollSetText.Call(hwnd, enrollPin, uintptr(unsafe.Pointer(&empty)))
			}
			return 1
		}
		if action != 0 || id != 1 && id != 2 {
			return 0
		}
		if id == 1 && d.ctx.Err() == nil {
			if !d.submit(hwnd) {
				return 1
			}
			choice = 1
		}
	case 0x113: // WM_TIMER
		if d.ctx.Err() == nil {
			return 0
		}
	case wmClose:
	default:
		return 0
	}
	enrollClose.Call(hwnd, choice)
	return 1
}

func promptEnrollment(ctx context.Context, setup, renewable bool) (windowsfull.MonitorTarget, bool, error) {
	hwnd, err := activeWindow(ctx)
	if err != nil {
		return windowsfull.MonitorTarget{}, false, errControl
	}
	return showEnrollment(ctx, hwnd, setup, renewable)
}

func showEnrollment(ctx context.Context, hwnd windows.HWND, setup, renewable bool) (windowsfull.MonitorTarget, bool, error) {
	d := &enrollmentDialog{ctx: ctx, renewable: renewable}
	if ctx.Err() != nil || !activeEnrollment.CompareAndSwap(nil, d) {
		return windowsfull.MonitorTarget{}, false, errControl
	}
	defer activeEnrollment.Store(nil)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	instance, _, _ := getModule.Call(0)
	b := enrollmentTemplate(setup, renewable)
	code, _, _ := enrollBox.Call(instance, uintptr(unsafe.Pointer(&b[0])), uintptr(hwnd), enrollProcedure, 0)
	runtime.KeepAlive(b)
	if ctx.Err() != nil || (code != 1 && code != 2) || code == 1 && !d.result.Valid() {
		return windowsfull.MonitorTarget{}, false, errControl
	}
	return d.result, code == 1, nil
}

func compareEnrollment(ctx context.Context, id, node string) error {
	h, err := activeWindow(ctx)
	if err != nil || !ingest.FullCollector(id) || !ingest.ValidID(node) {
		return errControl
	}
	title, err := windows.UTF16PtrFromString("Observer Desktop · 核对 Full 采集申请")
	if err != nil {
		return errControl
	}
	text, err := windows.UTF16PtrFromString("请在接收端的“采集器”页核对以下两项。\r\n\r\n申请 ID   " + id + "\r\n节点 ID   " + node + "\r\n\r\n两项完全一致再批准。关闭窗口后仍会等待审批。")
	if err != nil {
		return errControl
	}
	if code, err := windows.MessageBox(h, text, title, windows.MB_OK|windows.MB_ICONINFORMATION); err != nil || code != 1 || ctx.Err() != nil {
		return errControl
	}
	return nil
}
