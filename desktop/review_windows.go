package main

// Keep local control confirmations and pairing identifiers in native UI.
// The WebView receives only the outcome of the previously checked request.
import (
	"context"
	"runtime"
	"strings"
	"sync/atomic"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	reviewBody   = 601
	reviewAccept = 602
)

var (
	reviewProcedure = windows.NewCallback(reviewProc)
	activeReview    atomic.Pointer[localReview]
	measureReview   = gdi.NewProc("GetTextExtentExPointW")
)

type localReview struct {
	ctx           context.Context
	skin          dialogSkin
	message       string
	request, node string
	detail        *localShare
	lines         []reviewLine
}
type reviewLine struct {
	text  string
	title bool
	y     int
}

func (d *localReview) template() []uint16 {
	b := newTemplate("Tailnet Observer")
	if d.request != "" {
		b.heading("核对采集申请", "请在接收端的「采集器」页比对以下两项")
		b.item(nativeLabel, reviewBody, drawLabel, "申请 ID  "+d.request+"\r\n节点 ID  "+d.node+"\r\n两项完全一致再批准。关闭后仍会等待审批。")
		b.item(nativeButton, 2, drawButton, "关闭")
	} else if d.detail != nil {
		b.heading("共享详情", "查看此台电脑的共享设置。关闭不会改变访问权限。")
		b.item(nativeLabel, reviewBody, drawLabel, d.detail.name+"\r\n"+d.detail.path)
		b.item(nativeButton, 2, drawButton, "关闭")
	} else {
		b.heading("确认本机操作", "请先核对这项更改对当前连接的影响")
		b.item(nativeLabel, reviewBody, drawLabel, d.message)
		// Default focus and Escape must be safe even for disconnection.
		b.item(nativeButton, 2, drawButton, "取消")
		b.item(nativeButton, reviewAccept, drawButton, "确认继续")
	}
	return b
}

// Measure in the actual font and DPI, including unbroken device names and
// full-length identifiers. Never abbreviate a value used for approval.
func (d *localReview) wrap(dc uintptr, text string, title bool, y *int) bool {
	s := &d.skin
	font := s.regular
	if title {
		font = s.bold
	}
	old, _, _ := selectGDI.Call(dc, font)
	if old == 0 {
		return false
	}
	defer selectGDI.Call(dc, old)
	chars := utf16.Encode([]rune(text))
	for len(chars) > 0 {
		var count int32
		var extent [2]int32
		ok, _, _ := measureReview.Call(dc, uintptr(unsafe.Pointer(&chars[0])), uintptr(len(chars)),
			uintptr(s.px(432)), uintptr(unsafe.Pointer(&count)), 0, uintptr(unsafe.Pointer(&extent)))
		if ok == 0 || count <= 0 || int(count) > len(chars) {
			return false
		}
		if chars[count-1] >= 0xd800 && chars[count-1] <= 0xdbff {
			count--
			if count == 0 {
				return false
			}
		}
		d.lines = append(d.lines, reviewLine{string(utf16.Decode(chars[:count])), title, *y})
		chars = chars[count:]
		*y += 24
	}
	return true
}

func (d *localReview) layout() bool {
	s := &d.skin
	dc, _, _ := user32.NewProc("GetDC").Call(s.hwnd)
	if dc == 0 {
		return false
	}
	defer user32.NewProc("ReleaseDC").Call(s.hwnd, dc)
	d.lines = nil
	y := 13
	switch {
	case d.detail != nil:
		if !d.wrap(dc, d.detail.name, true, &y) || !d.wrap(dc, d.detail.path, false, &y) {
			return false
		}
		y += 10
		if !d.wrap(dc, "其他设备能否访问，还取决于本机文件服务和网络策略。", false, &y) {
			return false
		}
	case d.request != "":
		for _, field := range []struct{ label, value string }{{"申请 ID", d.request}, {"节点 ID", d.node}} {
			if !d.wrap(dc, field.label, true, &y) || !d.wrap(dc, field.value, false, &y) {
				return false
			}
			y += 11
		}
		if !d.wrap(dc, "两项完全一致再批准。关闭后仍会等待审批。", false, &y) {
			return false
		}
	default:
		title, body, ok := strings.Cut(d.message, "？")
		if !ok || title == "" || !d.wrap(dc, title+"？", true, &y) {
			return false
		}
		for _, part := range strings.Split(strings.TrimSpace(body), "\n\n") {
			if part == "" {
				continue
			}
			y += 9
			if !d.wrap(dc, part, false, &y) {
				return false
			}
		}
	}
	const width = 520
	panel := y + 13
	height := panel + 164
	if !s.size(width, height, true) {
		return false
	}
	s.header(width)
	s.place(reviewBody, 24, 84, width-48, panel)
	if d.request == "" && d.detail == nil {
		s.place(2, width-252, panel+101, 100, 42)
		s.place(reviewAccept, width-144, panel+101, 120, 42)
	} else {
		s.place(2, width-132, panel+101, 108, 42)
	}
	return true
}

func (d *localReview) draw(v drawItem) bool {
	s := &d.skin
	switch v.id {
	case reviewBody:
		paper := s.soft
		if d.request == "" && d.detail == nil {
			paper = s.warning
		}
		s.box(v.dc, v.rect, 10, paper, paper)
		for _, line := range d.lines {
			face, ink := s.regular, s.ink
			if line.title {
				face, ink = s.bold, s.teal
				if d.request == "" && d.detail == nil {
					ink = s.amber
				}
			}
			r := v.rect.inset(s.px(16), 0)
			r.y, r.b = s.px(line.y), s.px(line.y+24)
			s.line(v.dc, r, face, ink, line.text, false)
		}
	case reviewAccept, 2:
		s.button(v, enrollmentText(s.hwnd, uintptr(v.id)), v.id == reviewAccept || d.request != "" || d.detail != nil)
	default:
		return false
	}
	return true
}

func (d *localReview) accepts(hwnd, w, l, foreground uintptr) bool {
	return d.request == "" && d.detail == nil && d.ctx.Err() == nil && hwnd != 0 && hwnd == d.skin.hwnd &&
		foreground == hwnd && w == reviewAccept && l != 0 && l == child(hwnd, reviewAccept)
}

func reviewProc(hwnd, msg, w, l uintptr) uintptr {
	d := activeReview.Load()
	if d == nil {
		return 0
	}
	switch msg {
	case wmInitDialog:
		if !d.skin.init(hwnd) || !d.layout() {
			enrollClose.Call(hwnd, 0)
		}
		return 1
	case wmCommand:
		if d.accepts(hwnd, w, l, uintptr(windows.GetForegroundWindow())) {
			enrollClose.Call(hwnd, 1)
			return 1
		}
		if w != 2 && w != 1 {
			return 0
		}
	case wmTimer:
		if d.ctx.Err() == nil {
			return 0
		}
	case wmClose:
	default:
		return d.skin.handle(msg, w, l, d.draw)
	}
	enrollClose.Call(hwnd, 2)
	return 1
}

func (d *localReview) show(owner windows.HWND) (bool, error) {
	if owner == 0 || d.ctx.Err() != nil || !activeReview.CompareAndSwap(nil, d) {
		return false, errControl
	}
	defer activeReview.Store(nil)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	instance, _, _ := getModule.Call(0)
	b := d.template()
	code, _, _ := enrollBox.Call(instance, uintptr(unsafe.Pointer(&b[0])), uintptr(owner), reviewProcedure, 0)
	runtime.KeepAlive(b)
	if d.ctx.Err() != nil || code != 1 && code != 2 {
		return false, errControl
	}
	return code == 1, nil
}
