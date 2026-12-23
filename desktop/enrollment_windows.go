package main

import (
	"context"
	"net/netip"
	"runtime"
	"strings"
	"sync/atomic"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"golang.org/x/sys/windows"
)

const (
	enrollAddress = 301
	enrollPin     = 302
	enrollRenew   = 303
	enrollHint    = 304
	enrollPinText = 305
	enrollLabel   = 306
	enrollNote    = 309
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
	ctx                      context.Context
	renewable                bool
	result                   windowsfull.MonitorTarget
	skin                     dialogSkin
	https, invalid, pinError bool
}

// The first run and the settings page share the same native form and
// validation. HTTPS pinning and renewal use space only when applicable.
func enrollmentTemplate(setup, renewable bool) []uint16 {
	skip := "取消"
	if setup {
		skip = "稍后配置"
	}
	b := newTemplate("Tailnet Observer · 配置监控")
	if renewable {
		b.heading("配置监控接收端", "更换地址后，原接收端的授权和待发数据会单独保留。")
	} else {
		b.heading("连接监控服务器", "在同一 Tailnet 内申请采集权限，现有 VPN 连接保持不变。")
	}
	b.item(nativeLabel, enrollLabel, drawLabel, "服务器地址")
	b.item(nativeEdit, enrollAddress, textEntry, "")
	b.item(nativeLabel, enrollHint, drawLabel, normalHint)
	b.item(nativeLabel, enrollPinText, drawLabel&^nativeVisible, "服务器的 Tailnet IP")
	b.item(nativeEdit, enrollPin, textEntry&^nativeVisible, "")
	if renewable {
		b.item(nativeButton, enrollRenew, nativeVisible|nativeTab|3, "重新申请，保留原有凭据和历史队列")
	}
	note := "在服务端「采集器」页批准后自动开始采集。按私网设置上报节点和链路，默认每 30 秒一次。"
	if renewable {
		note = "获批并确认注册后切换。切回原地址时保留原授权，无需勾选重新申请。"
	}
	b.item(nativeLabel, enrollNote, drawLabel, note)
	b.item(nativeButton, 2, drawButton, skip)
	b.item(nativeButton, 1, drawButton, "申请并启动采集")
	return b
}

const normalHint = "填写面板的 Tailnet IPv4 或 HTTPS 地址，默认端口 8080。"

func (d *enrollmentDialog) layout(first bool) bool {
	s := &d.skin
	const width = 522
	const margin = 24
	const inner = width - 2*margin
	s.fields = nil
	s.header(width)
	s.place(enrollLabel, margin, 90, inner, 22)
	s.edit(enrollAddress, margin, 118, inner)
	y := 164
	if d.https {
		s.place(enrollPinText, margin, y+7, inner, 22)
		s.edit(enrollPin, margin, y+35, inner)
		y += 81
	}
	for _, id := range []uintptr{enrollPinText, enrollPin} {
		mode := uintptr(0)
		if d.https {
			mode = 5
		}
		enrollShow.Call(child(s.hwnd, id), mode)
	}
	s.place(enrollHint, margin, y, inner, 22)
	y += 36
	if d.renewable {
		s.place(enrollRenew, margin, y, inner, 24)
		y += 38
	}
	s.place(enrollNote, margin, y, inner, 72)
	y += 92
	s.place(2, width-margin-258, y, 94, 42)
	s.place(1, width-margin-156, y, 158, 42)
	if !s.size(width, y+62, first) {
		return false
	}
	redraw(s.hwnd)
	return true
}

func (d *enrollmentDialog) draw(v drawItem) bool {
	s := &d.skin
	switch v.id {
	case enrollLabel, enrollPinText:
		s.line(v.dc, v.rect, s.bold, s.ink, enrollmentText(s.hwnd, uintptr(v.id)), false)
	case enrollHint:
		color := s.muted
		if d.invalid {
			color = s.alert
		}
		s.line(v.dc, v.rect, s.small, color, enrollmentText(s.hwnd, enrollHint), false)
	case enrollNote:
		s.box(v.dc, v.rect, 10, s.soft, s.soft)
		r := v.rect.inset(s.px(14), 0)
		r.y = s.px(11)
		r.b = s.px(34)
		title, detail := "在服务端「采集器」页批准后自动开始采集", "上报节点和链路，默认每 30 秒一次。隐藏到托盘可继续采集。"
		if d.renewable {
			title, detail = "新接收端批准并确认注册后才切换", "切回原地址时，若原授权仍有效，请勿勾选「重新申请」。"
		}
		s.line(v.dc, r, s.bold, s.ink, title, false)
		r.y = s.px(36)
		r.b = s.px(60)
		s.line(v.dc, r, s.small, s.muted, detail, false)
	default:
		return false
	}
	return true
}

func (d *enrollmentDialog) updateHint(hwnd uintptr, invalid bool) {
	d.invalid = invalid
	hint := normalHint
	if d.https {
		hint = "HTTPS 需要域名和对应的私网 IP。请勿填写路径或登录链接。"
	}
	if invalid {
		hint = "请检查地址。仅支持私网 IPv4 或 HTTPS 域名，端口为 8080。"
		if d.pinError {
			hint = "请检查地址。请填写与 HTTPS 域名对应的 Tailnet IP。"
		}
	}
	setCaption(hwnd, enrollHint, hint)
	d.skin.invalid = 0
	if invalid {
		d.skin.invalid = enrollAddress
		if d.pinError {
			d.skin.invalid = enrollPin
		}
	}
	redraw(child(hwnd, enrollHint))
	redraw(hwnd)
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
		d.pinError = false
		if d.https {
			ip, err := netip.ParseAddr(strings.TrimSpace(enrollmentText(hwnd, enrollPin)))
			d.pinError = err != nil || !protocol.IsTailnetIP(ip) || ip.Is4In6()
		}
		d.updateHint(hwnd, true)
		return false
	}
	if d.renewable {
		checked, _, _ := enrollCheck.Call(hwnd, enrollRenew)
		target.Renew = checked == 1
	}
	d.result = target
	return true
}

func enrollmentProc(hwnd, msg, w, l uintptr) uintptr {
	d := activeEnrollment.Load()
	if d == nil {
		return 0
	}
	choice := uintptr(2)
	switch msg {
	case wmInitDialog:
		if d.skin.init(hwnd) && d.layout(true) {
			d.skin.cue(enrollAddress, "Tailnet IPv4 或 https://…")
			d.skin.cue(enrollPin, "仅用于连接这台服务器")
			if d.renewable {
				d.skin.font(enrollRenew, d.skin.regular)
			}
			return 1
		}
		choice = 0
	case wmCommand:
		id, action := w&0xffff, w>>16
		if id == enrollAddress || id == enrollPin {
			if action == 0x300 { // EN_CHANGE
				https := strings.HasPrefix(strings.TrimSpace(enrollmentText(hwnd, enrollAddress)), "https://")
				changed := https != d.https
				if changed {
					d.https = https
					if !https {
						setCaption(hwnd, enrollPin, "")
					}
					if !d.layout(false) {
						enrollClose.Call(hwnd, 0)
						return 1
					}
				}
				if d.invalid || changed {
					d.updateHint(hwnd, false)
				}
			} else if action == 0x100 || action == 0x200 { // EN_SETFOCUS / EN_KILLFOCUS
				redraw(hwnd)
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
	case wmTimer:
		if d.ctx.Err() == nil {
			return 0
		}
	case wmClose:
	default:
		return d.skin.handle(msg, w, l, d.draw)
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
	_, err = (&localReview{ctx: ctx, request: id, node: node}).show(h)
	return err
}
