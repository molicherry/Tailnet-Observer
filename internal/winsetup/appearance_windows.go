//go:build windows && amd64

package winsetup

import (
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"golang.org/x/sys/windows"
)

// All action controls remain system buttons, with their native names,
// checked state, keyboard navigation and default-button semantics. The
// sidebar is informational only. No WebView runs in the elevated process.
var (
	invalidateWindow = ui.NewProc("InvalidateRect")
	mapDialogRect    = ui.NewProc("MapDialogRect")
	moveControl      = ui.NewProc("SetWindowPos")
	setResult        = ui.NewProc("SetWindowLongPtrW")
	textColor        = gdi.NewProc("SetTextColor")
	bgColor          = gdi.NewProc("SetBkColor")
	bgMode           = gdi.NewProc("SetBkMode")
	stockObject      = gdi.NewProc("GetStockObject")
	brushColor       = gdi.NewProc("SetDCBrushColor")
	selectObject     = gdi.NewProc("SelectObject")
	fillBox          = ui.NewProc("FillRect")
	fillRegion       = gdi.NewProc("FillRgn")
	roundRegion      = gdi.NewProc("CreateRoundRectRgn")
	drawText         = ui.NewProc("DrawTextW")
)

type box struct{ left, top, right, bottom int32 }

func (r box) inset(n int32) box { return box{r.left + n, r.top + n, r.right - n, r.bottom - n} }

func units(hwnd uintptr, r box) box {
	ok, _, _ := mapDialogRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	if ok == 0 {
		return box{}
	}
	return r
}

func positionControls(hwnd uintptr, s setupSteps) bool {
	place := func(id uintptr, r box) bool {
		r = units(hwnd, r)
		if r.right <= r.left || r.bottom <= r.top {
			return false
		}
		ok, _, _ := moveControl.Call(control(hwnd, id), 0, uintptr(r.left), uintptr(r.top),
			uintptr(r.right-r.left), uintptr(r.bottom-r.top), 0x14) // no activation or z-order change
		return ok != 0
	}
	body := box{132, 63, 466, 185}
	// The optional actions have their own row and never share a hit target
	// with the primary action. Restore all moved controls on page changes.
	logBox := box{130, 237, 192, 260}
	if s.moreAvailable() {
		logBox = box{205, 237, 267, 260}
	}
	if !place(detailsID, logBox) {
		return false
	}
	if s.page == desktopStep {
		body.bottom = 146
		x := int32(132)
		if !place(recheckID, box{x, 153, x + 70, 176}) {
			return false
		}
		x += 76
		if s.installed && !s.updating {
			if !place(trayID, box{x, 153, x + 76, 176}) {
				return false
			}
			x += 82
		}
		return place(bodyID, body) && place(independentID, box{x, 153, x + 87, 176}) &&
			place(backID, box{x + 93, 153, x + 175, 176}) && place(nextID, box{291, 237, 405, 260})
	}
	if s.page == recommendStep {
		left := int32(292)
		if s.expanded {
			left = 319
			if !place(detailsID, box{195, 237, 252, 260}) || !place(backID, box{256, 237, 315, 260}) {
				return false
			}
		}
		return place(bodyID, body) && place(moreID, box{130, 237, 191, 260}) &&
			place(nextID, box{left, 237, 405, 260})
	}
	if s.needsConsent() {
		body.bottom = 157
	}
	return place(bodyID, body) && place(backID, box{262, 237, 326, 260}) &&
		place(nextID, box{331, 237, 406, 260}) && place(recheckID, box{196, 237, 258, 260})
}

func highContrast() bool {
	var q struct {
		size, flags uint32
		scheme      *uint16
	}
	q.size = uint32(unsafe.Sizeof(q))
	ok, _, _ := ui.NewProc("SystemParametersInfoW").Call(0x42, uintptr(q.size), uintptr(unsafe.Pointer(&q)), 0)
	return ok == 0 || q.flags&1 != 0
}

// Colours are specified as RRGGBB throughout and converted to COLORREF once.
func winRGB(c uint32) uintptr {
	return uintptr((c&0xff)<<16 | c&0xff00 | c>>16)
}

const (
	paper   = 0xffffff
	ink     = 0x142d36
	caption = 0x50646d
	green   = 0x006d5d
	mint    = 0xeaf7f4
	slate   = 0x304c56
	line    = 0xd5e2e2
	amber   = 0x875120
	sand    = 0xfff5e7
)

type canvas uintptr

func (dc canvas) fill(r box, color uint32, radius int32) {
	brush, _, _ := stockObject.Call(18) // DC_BRUSH belongs to the caller's DC
	brushColor.Call(uintptr(dc), winRGB(color))
	if radius > 0 {
		shape, _, _ := roundRegion.Call(uintptr(r.left), uintptr(r.top), uintptr(r.right+1), uintptr(r.bottom+1), uintptr(radius*2), uintptr(radius*2))
		if shape != 0 {
			fillRegion.Call(uintptr(dc), shape, brush)
			deleteObject.Call(shape)
			return
		}
	}
	fillBox.Call(uintptr(dc), uintptr(unsafe.Pointer(&r)), brush)
}

func (dc canvas) label(r box, value string, color uint32, h, weight int32, flags uintptr) {
	p, e := windows.UTF16PtrFromString(value)
	if e != nil {
		return
	}
	if h > 0 {
		face, err := windows.UTF16PtrFromString("Microsoft YaHei UI")
		if err != nil {
			return
		}
		font, _, _ := createFont.Call(uintptr(-h), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(face)))
		if font != 0 {
			old, _, _ := selectObject.Call(uintptr(dc), font)
			defer func() { selectObject.Call(uintptr(dc), old); deleteObject.Call(font) }()
		}
	}
	textColor.Call(uintptr(dc), winRGB(color))
	bgMode.Call(uintptr(dc), 1)
	drawText.Call(uintptr(dc), uintptr(unsafe.Pointer(p)), ^uintptr(0), uintptr(unsafe.Pointer(&r)), flags|0x24) // single line, vertically centred
}

func (s setupSteps) warning() bool {
	return s.page == ownershipStep || s.page == reviewStep || s.page == desktopRetryStep || s.page == problemStep || s.eligible == blocked || s.page == updateSwitchStep || s.page == updateUndoStep ||
		s.page == methodStep && validMethod(s.viewing) && s.viewing != s.eligible
}

func (s setupSteps) background(hwnd uintptr, dc canvas) {
	dc.fill(units(hwnd, box{0, 0, 486, 273}), paper, 0)
	dc.fill(units(hwnd, box{112, 226, 486, 227}), 0xeaf0f1, 0)
	radius := units(hwnd, box{0, 0, 5, 4}).bottom
	for i, p := range s.panels() {
		y := int32(61 + 42*i)
		dc.panelIcon(units(hwnd, box{132, y, 155, y + 19}), p.symbol)
	}
	if s.page == methodStep {
		for j, m := range methods {
			top := int32(57 + j*42)
			r := units(hwnd, box{131, top, 466, top + 37})
			edge := uint32(line)
			if s.viewing == m.action {
				edge = green
				if m.action != s.eligible {
					edge = amber
				}
			}
			dc.fill(r, edge, radius)
			thickness := int32(1)
			if s.viewing == m.action {
				thickness = 2
			}
			dc.fill(r.inset(thickness), paper, radius-1)
		}
	}
	fg, bg := uint32(green), uint32(mint)
	if s.warning() {
		fg, bg = amber, sand
	}
	dc.fill(units(hwnd, box{131, 187, 467, 224}), bg, radius)
	symbol := "i"
	if s.warning() {
		symbol = "!"
	}
	circle := units(hwnd, box{139, 194, 151, 205})
	side := min(circle.right-circle.left, circle.bottom-circle.top)
	circle.bottom, circle.right = circle.top+side, circle.left+side
	dc.fill(circle, fg, side/2)
	dc.label(circle, symbol, paper, side*3/4, 700, 1)
}

func (dc canvas) panelIcon(r box, kind string) {
	side := min(r.right-r.left, r.bottom-r.top)
	r.right, r.bottom = r.left+side, r.top+side
	dc.fill(r, mint, side/4)
	pen, _, _ := gdi.NewProc("CreatePen").Call(0, uintptr(max(int32(2), side/22)), winRGB(green))
	if pen == 0 {
		return
	}
	old, _, _ := selectObject.Call(uintptr(dc), pen)
	defer func() { selectObject.Call(uintptr(dc), old); deleteObject.Call(pen) }()
	stroke := func(points ...int32) {
		for i := 0; i < len(points); i += 2 {
			x, y := r.left+side*points[i]/32, r.top+side*points[i+1]/32
			if i == 0 {
				gdi.NewProc("MoveToEx").Call(uintptr(dc), uintptr(x), uintptr(y), 0)
			} else {
				gdi.NewProc("LineTo").Call(uintptr(dc), uintptr(x), uintptr(y))
			}
		}
	}
	switch kind {
	case "computer":
		stroke(9, 9, 23, 9, 24, 10, 24, 20, 8, 20, 8, 10, 9, 9)
		stroke(16, 20, 16, 23)
		stroke(12, 23, 20, 23)
	case "switch":
		stroke(8, 12, 23, 12, 19, 8)
		stroke(24, 20, 9, 20, 13, 24)
	case "shield":
		stroke(16, 7, 23, 10, 23, 16, 21, 21, 16, 25, 11, 21, 9, 16, 9, 10, 16, 7)
		stroke(13, 16, 15, 18, 19, 14)
	case "chart":
		stroke(8, 22, 8, 16)
		stroke(13, 22, 13, 11)
		stroke(18, 22, 18, 14)
		stroke(23, 22, 23, 8)
	}
}

type drawnControl struct {
	kind, id, item, action, state uint32
	hwnd                          uintptr
	dc                            canvas
	bounds                        box
	data                          uintptr
}

func (d *setupDialog) sidebar(hwnd uintptr, c *drawnControl) {
	r, dc := c.bounds, c.dc
	u := func(x, y, end, bottom int32) box { return units(hwnd, box{x, y, end, bottom}) }
	fg, shade, accent, bg := uint32(paper), uint32(0xbad2d2), uint32(0x6aecd0), uint32(0x0d3538)
	if d.contrast {
		system := func(n uintptr) uint32 {
			clr, _, _ := ui.NewProc("GetSysColor").Call(n)
			return uint32(winRGB(uint32(clr)))
		}
		fg, bg = system(8), system(5)
		shade, accent = fg, fg
	}
	dc.fill(r, bg, 0)
	size := u(0, 0, 22, 0).right
	instance, _, _ := ui.NewProc("GetWindowLongPtrW").Call(hwnd, ^uintptr(5)) // GWLP_HINSTANCE
	if icon, _, _ := ui.NewProc("LoadImageW").Call(instance, 3, 1, uintptr(size), uintptr(size), 0x8000); icon != 0 {
		pos := u(13, 17, 0, 0)
		ui.NewProc("DrawIconEx").Call(uintptr(dc), uintptr(pos.left), uintptr(pos.top), icon, uintptr(size), uintptr(size), 0, 0, 3)
	}
	em := u(0, 0, 0, 7).bottom
	dc.label(u(40, 14, 109, 25), "Tailnet", fg, em, 600, 0)
	dc.label(u(40, 24, 109, 35), "Observer", fg, em, 600, 0)
	steps := []string{"准备安装", "选择方式", "确认操作"}
	active := int(d.steps.page)
	switch d.steps.page {
	case recommendStep:
		steps = []string{"检查完成", "确认安装"}
		active = 1
		if d.steps.eligible == blocked {
			steps, active = []string{"检查安装条件"}, 0
		} else if d.steps.eligible == resume {
			steps[1] = "查看进度"
		}
	case problemStep:
		steps, active = []string{"需要处理"}, 0
	case originalOnlineStep:
		steps, active = []string{"已核对连接"}, 0
	case updateStep, updateSwitchStep, updateKeepStep:
		steps = []string{"检查更新", "切换核心", "验证连接"}
		active = int(d.steps.page - updateStep)
	case updateUndoStep:
		steps = []string{"更新恢复"}
		active = 0
	case completeStep:
		active = 3
	case desktopStep, desktopRetryStep:
		steps = []string{"客户端维护"}
		active = 0
	case ownershipStep:
		steps = []string{"核对安装", "确认转换"}
		active = 1
	case progressStep:
		steps = []string{"正在处理"}
		active = 0
	}
	for i, title := range steps {
		y := int32(70 + i*34)
		circle := u(14, y, 28, y+14)
		side := min(circle.right-circle.left, circle.bottom-circle.top)
		circle.bottom, circle.right = circle.top+side, circle.left+side
		x := (circle.left + circle.right) / 2
		if i+1 < len(steps) {
			dc.fill(box{x, circle.bottom + 3, x + 1, u(0, y+34, 0, 0).top - 3}, shade, 0)
		}
		color, letter, weight := shade, shade, int32(400)
		if i <= active {
			color = accent
			letter = bg
			weight = 600
		}
		dc.fill(circle, color, side/2)
		if i > active {
			dc.fill(circle.inset(1), bg, side/2-1)
		}
		num := string(rune('1' + i))
		if i < active {
			num = "✓"
		}
		dc.label(circle, num, letter, em-1, 600, 1)
		if i == active {
			color = fg
		}
		titleBox := u(34, y, 110, y+14)
		titleBox.bottom = circle.bottom
		dc.label(titleBox, title, color, em, weight, 0)
	}
	dc.label(u(14, 231, 110, 244), "Windows Full", fg, em, 600, 0)
	dc.label(u(14, 244, 110, 256), release.WindowsCoreBase+"   /   x64", shade, em-1, 400, 0)
}

type customButton struct {
	hwnd, id uintptr
	code     uint32
	_        uint32 // trailing alignment of the x64 NMHDR
	stage    uint32
	dc       canvas
	bounds   box
	spec     uintptr
	state    uint32
	param    uintptr
}

func customAction(hwnd, id, primary uintptr, b *customButton) bool {
	if b == nil || b.id != id || b.code != 0xfffffff4 || b.stage != 1 || b.hwnd != control(hwnd, id) {
		return false
	}
	var buffer [96]uint16
	length, _, _ := ui.NewProc("GetWindowTextW").Call(b.hwnd, uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	if length == 0 || length >= uintptr(len(buffer)-1) {
		return false
	}
	bg, fg, edge := uint32(paper), uint32(slate), uint32(line)
	enabled, _, _ := windowEnabled.Call(b.hwnd)
	switch {
	case enabled == 0 || b.state&4 != 0:
		bg, fg, edge = 0xf2f5f5, 0x73848c, 0xe2eaea
	case id == primary:
		bg, fg = green, paper
		if b.state&0x40 != 0 {
			bg = 0x008372
		}
		if b.state&1 != 0 {
			bg = 0x004e44
		}
		edge = bg
	case b.state&1 != 0:
		bg, fg, edge = 0xd9efea, green, green
	case b.state&0x40 != 0:
		bg, fg, edge = mint, green, green
	}
	dc, r := b.dc, b.bounds
	dc.fill(r, paper, 0)
	radius := max(int32(4), (r.bottom-r.top)/6)
	dc.fill(r, edge, radius)
	dc.fill(r.inset(1), bg, radius-1)
	dc.label(r, windows.UTF16ToString(buffer[:length]), fg, 0, 400, 1|0x100000) // honour Alt accelerators, hide prefix normally
	if b.state&0x10 != 0 {
		focus := r.inset(4)
		ui.NewProc("DrawFocusRect").Call(uintptr(dc), uintptr(unsafe.Pointer(&focus)))
	}
	setResult.Call(hwnd, 0, 4) // DWLP_MSGRESULT = CDRF_SKIPDEFAULT
	return true
}

func fieldColors(dc uintptr, fg, bg uint32) uintptr {
	textColor.Call(dc, winRGB(fg))
	bgColor.Call(dc, winRGB(bg))
	brushColor.Call(dc, winRGB(bg))
	brush, _, _ := stockObject.Call(18)
	return brush
}

func (d *logWindow) draw(hwnd, msg, wp, lp uintptr) (uintptr, bool) {
	if msg == 0x1a {
		d.contrast = highContrast()
		invalidateWindow.Call(hwnd, 0, 1)
	}
	if d.contrast {
		return 0, false
	}
	switch msg {
	case 0x14: // WM_ERASEBKGND
		dc := canvas(wp)
		dc.fill(units(hwnd, box{0, 0, 464, 280}), paper, 0)
		dc.fill(units(hwnd, box{0, 0, 464, 2}), green, 0)
		return 1, true
	case 0x138, 0x135, 0x133:
		fg, bg := uint32(caption), uint32(paper)
		switch lp {
		case control(hwnd, logTitleID):
			fg = ink
		case control(hwnd, logBodyID):
			fg, bg = slate, 0xf5f9f9
		}
		return fieldColors(wp, fg, bg), true
	case 0x4e:
		switch wp {
		case logRefreshID, logCopyID, cancelID:
			if customAction(hwnd, wp, logCopyID, *(**customButton)(unsafe.Pointer(&lp))) {
				return 1, true
			}
		}
	}
	return 0, false
}

func (d *setupDialog) draw(hwnd, msg, wp, lp uintptr) (uintptr, bool) {
	if msg == 0x2b && wp == sidebarID && lp != 0 { // WM_DRAWITEM
		c := *(**drawnControl)(unsafe.Pointer(&lp))
		if c.id == sidebarID && c.hwnd == control(hwnd, sidebarID) {
			d.sidebar(hwnd, c)
			return 1, true
		}
	}
	if msg == 0x1a { // WM_SETTINGCHANGE
		d.contrast = highContrast()
		invalidateWindow.Call(hwnd, 0, 1)
	}
	if d.contrast {
		return 0, false
	}
	switch msg {
	case 0x14: // WM_ERASEBKGND
		d.steps.background(hwnd, canvas(wp))
		return 1, true
	case 0x138, 0x135: // WM_CTLCOLORSTATIC, WM_CTLCOLORBTN
		fg, bg := uint32(ink), uint32(paper)
		switch lp {
		case control(hwnd, descriptionID), control(hwnd, 221), control(hwnd, 222), control(hwnd, 223), control(hwnd, 241), control(hwnd, 242), control(hwnd, 243):
			fg = caption
		case control(hwnd, stepID):
			fg = green
		case control(hwnd, footerID):
			fg, bg = green, mint
			if d.steps.warning() {
				fg, bg = amber, sand
			}
		}
		return fieldColors(wp, fg, bg), true
	case 0x4e: // WM_NOTIFY
		switch wp {
		case nextID, cancelID, detailsID, backID, recheckID, independentID, trayID, moreID:
			if customAction(hwnd, wp, nextID, *(**customButton)(unsafe.Pointer(&lp))) {
				return 1, true
			}
		}
	}
	return 0, false
}
