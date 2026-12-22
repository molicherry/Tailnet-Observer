package main

// Native dialogs share the desktop palette and spacing. The template contains
// only standard Win32 controls, including a real keyboard-navigable list box.
// Network names and addresses never have to cross the WebView bridge.
import (
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	nativeButton  = 0x80
	nativeEdit    = 0x81
	nativeLabel   = 0x82
	nativeList    = 0x83
	nativeTab     = 0x00010000
	nativeVisible = 0x10000000
	drawButton    = nativeVisible | nativeTab | 11   // BS_OWNERDRAW
	drawLabel     = nativeVisible | 0x04000000 | 13  // SS_OWNERDRAW
	textEntry     = nativeVisible | nativeTab | 0x80 // ES_AUTOHSCROLL
	wmDrawItem    = 0x2b
	wmCommand     = 0x111
	wmInitDialog  = 0x110
	wmTimer       = 0x113
	wmDestroy     = 0x2
	wmSetFont     = 0x30
	dialogHeading = 401
	dialogIntro   = 402
	dialogMark    = 403
)

type dialogTemplate []uint16

func (b *dialogTemplate) text(s string) {
	*b = append(*b, utf16.Encode([]rune(s))...)
	*b = append(*b, 0)
}
func newTemplate(caption string) dialogTemplate {
	// WS_POPUP | WS_CLIPCHILDREN | WS_CAPTION | WS_SYSMENU |
	// DS_CENTER | DS_SETFONT | DS_MODALFRAME
	b := dialogTemplate{0x08c0, 0x82c8, 0, 0, 0, 0, 0, 285, 145, 0, 0}
	b.text(caption)
	b = append(b, 9)
	b.text("Microsoft YaHei UI")
	return b
}
func (b *dialogTemplate) item(kind, id uint16, style uint32, title string) {
	if len(*b)%2 != 0 {
		*b = append(*b, 0)
	}
	style |= 0x40000000 // WS_CHILD
	*b = append(*b, uint16(style), uint16(style>>16), 0, 0, 0, 0, 1, 1, id, 0xffff, kind)
	b.text(title)
	*b = append(*b, 0)
	(*b)[4]++
}
func (b *dialogTemplate) heading(title, description string) {
	b.item(nativeLabel, dialogMark, drawLabel, "")
	b.item(nativeLabel, dialogHeading, drawLabel, title)
	b.item(nativeLabel, dialogIntro, drawLabel, description)
}

var (
	gdi            = windows.NewLazySystemDLL("gdi32.dll")
	makeFace       = gdi.NewProc("CreateFontW")
	deleteGDI      = gdi.NewProc("DeleteObject")
	selectGDI      = gdi.NewProc("SelectObject")
	getStock       = gdi.NewProc("GetStockObject")
	dcBrushColor   = gdi.NewProc("SetDCBrushColor")
	dcPenColor     = gdi.NewProc("SetDCPenColor")
	dcTextColor    = gdi.NewProc("SetTextColor")
	dcBackground   = gdi.NewProc("SetBkColor")
	dcTextMode     = gdi.NewProc("SetBkMode")
	roundedRect    = gdi.NewProc("RoundRect")
	fillBox        = user32.NewProc("FillRect")
	drawText       = user32.NewProc("DrawTextW")
	nativeSend     = user32.NewProc("SendMessageW")
	positionWindow = user32.NewProc("SetWindowPos")
	clientBounds   = user32.NewProc("GetClientRect")
	windowBounds   = user32.NewProc("GetWindowRect")
	invalidate     = user32.NewProc("InvalidateRect")
	getDPI         = user32.NewProc("GetDpiForWindow")
	focusWindow    = user32.NewProc("GetFocus")
	enableWindow   = user32.NewProc("EnableWindow")
	getMonitor     = user32.NewProc("MonitorFromWindow")
	monitorInfo    = user32.NewProc("GetMonitorInfoW")
	sysColor       = user32.NewProc("GetSysColor")
	screenOptions  = user32.NewProc("SystemParametersInfoW")
	saveDC         = gdi.NewProc("SaveDC")
	restoreDC      = gdi.NewProc("RestoreDC")
)

type bounds struct{ x, y, r, b int32 }
type drawItem struct {
	kind, id, index, action, state uint32
	window, dc                     uintptr
	rect                           bounds
	data                           uintptr
}

// WM_DRAWITEM carries a system-owned DRAWITEMSTRUCT, not a Go pointer.
// Copy only that fixed-size structure before returning to the message loop.
func drawInfo(hwnd, id, ptr uintptr) (drawItem, bool) {
	var info drawItem
	var n uintptr
	size := unsafe.Sizeof(info)
	if ptr == 0 || windows.ReadProcessMemory(windows.CurrentProcess(), ptr, (*byte)(unsafe.Pointer(&info)), size, &n) != nil ||
		n != size || uintptr(info.id) != id || info.dc == 0 || info.window == 0 || info.window != child(hwnd, id) {
		return drawItem{}, false
	}
	return info, true
}

func child(hwnd, id uintptr) uintptr {
	h, _, _ := enrollGetItem.Call(hwnd, id)
	return h
}
func setCaption(hwnd, id uintptr, text string) bool {
	p, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return false
	}
	ok, _, _ := enrollSetText.Call(hwnd, id, uintptr(unsafe.Pointer(p)))
	return ok != 0
}
func redraw(win uintptr) {
	if win != 0 {
		invalidate.Call(win, 0, 1)
	}
}

type palette struct {
	paper, ink, muted, faint, edge, teal, accentInk, wash, soft, amber, warning, alert, pressed uintptr
}

func rgb(color uintptr) uintptr { return (color&255)<<16 | color&0xff00 | color>>16 }
func dialogColors() palette {
	var high struct {
		size, flags uint32
		scheme      uintptr
	}
	high.size = uint32(unsafe.Sizeof(high))
	if ok, _, _ := screenOptions.Call(0x42, uintptr(high.size), uintptr(unsafe.Pointer(&high)), 0); ok != 0 && high.flags&1 != 0 {
		sys := func(id uintptr) uintptr { x, _, _ := sysColor.Call(id); return x }
		p, ink, line, accent, onAccent := sys(5), sys(8), sys(6), sys(13), sys(14)
		return palette{p, ink, ink, ink, line, accent, onAccent, p, p, ink, p, ink, accent}
	}
	return palette{rgb(0xffffff), rgb(0x142c37), rgb(0x516576), rgb(0x64798a), rgb(0xd5e0e4),
		rgb(0x086b5d), rgb(0xffffff), rgb(0xe5f6f1), rgb(0xf2f6f8), rgb(0x995518), rgb(0xfff3e1),
		rgb(0xb13433), rgb(0x045348)}
}

type entryFrame struct {
	id   uintptr
	rect bounds
}
type dialogSkin struct {
	icon    uintptr
	fields  []entryFrame
	invalid uintptr
	hwnd    uintptr
	dpi     int
	palette
	regular, bold, small, heading uintptr
}

func (s *dialogSkin) px(x int) int32 { return int32((x*s.dpi + 48) / 96) }
func (s *dialogSkin) init(hwnd uintptr) bool {
	s.hwnd, s.dpi, s.palette = hwnd, 96, dialogColors()
	if getDPI.Find() == nil {
		if dpi, _, _ := getDPI.Call(hwnd); dpi >= 96 && dpi <= 768 {
			s.dpi = int(dpi)
		}
	}
	face := windows.StringToUTF16Ptr("Microsoft YaHei UI")
	font := func(height, weight int) uintptr {
		f, _, _ := makeFace.Call(uintptr(-s.px(height)), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(face)))
		return f
	}
	s.regular, s.bold, s.small, s.heading = font(14, 400), font(14, 600), font(13, 400), font(20, 600)
	if s.regular == 0 || s.bold == 0 || s.small == 0 || s.heading == 0 {
		return false
	}
	s.icon = nativeIcon(int(s.px(42)))
	if s.icon == 0 {
		return false
	}
	nativeSend.Call(hwnd, 0x80, 0, s.icon)
	nativeSend.Call(hwnd, 0x80, 1, s.icon)
	timer, _, _ := enrollTimer.Call(hwnd, 1, 500, 0)
	return timer != 0
}

func (s *dialogSkin) close() {
	if s.icon != 0 {
		freeIcon.Call(s.icon)
	}
	for _, h := range []uintptr{s.regular, s.bold, s.small, s.heading} {
		if h != 0 {
			deleteGDI.Call(h)
		}
	}
	*s = dialogSkin{}
}

// All coordinates below are 96-DPI logical pixels. Bound the dialog to
// the current monitor's work area, keeping the top still when HTTPS expands.
func (s *dialogSkin) workArea() bounds {
	var info struct {
		size          uint32
		monitor, work bounds
		flags         uint32
	}
	info.size = uint32(unsafe.Sizeof(info))
	h, _, _ := getMonitor.Call(s.hwnd, 2)
	if ok, _, _ := monitorInfo.Call(h, uintptr(unsafe.Pointer(&info))); ok == 0 {
		return bounds{0, 0, s.px(1024), s.px(760)}
	}
	return info.work
}
func (s *dialogSkin) size(w, h int, center bool) bool {
	var a, b bounds
	outer, _, _ := windowBounds.Call(s.hwnd, uintptr(unsafe.Pointer(&a)))
	inner, _, _ := clientBounds.Call(s.hwnd, uintptr(unsafe.Pointer(&b)))
	if outer == 0 || inner == 0 {
		return false
	}
	width, height := a.r-a.x-b.r+s.px(w), a.b-a.y-b.b+s.px(h)
	x, y := a.x, a.y
	if center {
		x = (a.x + a.r - width) / 2
		y = (a.y + a.b - height) / 2
	}
	work := s.workArea()
	x = max(work.x, min(x, work.r-width))
	y = max(work.y, min(y, work.b-height))
	ok, _, _ := positionWindow.Call(s.hwnd, 0, uintptr(x), uintptr(y), uintptr(width), uintptr(height), 0x14)
	return ok != 0
}
func (s *dialogSkin) place(id uintptr, x, y, w, h int) {
	c := child(s.hwnd, id)
	positionWindow.Call(c, 0, uintptr(s.px(x)), uintptr(s.px(y)), uintptr(s.px(x+w)-s.px(x)), uintptr(s.px(y+h)-s.px(y)), 0x14)
}
func (s *dialogSkin) header(width int) {
	s.place(dialogMark, 24, 23, 42, 42)
	s.place(dialogHeading, 80, 17, width-100, 28)
	s.place(dialogIntro, 80, 46, width-100, 22)
}
func (s *dialogSkin) font(id, font uintptr) { nativeSend.Call(child(s.hwnd, id), wmSetFont, font, 0) }
func (s *dialogSkin) cue(id uintptr, text string) {
	s.font(id, s.regular)
	if p, err := windows.UTF16PtrFromString(text); err == nil {
		nativeSend.Call(child(s.hwnd, id), 0x1501, 1, uintptr(unsafe.Pointer(p))) // EM_SETCUEBANNER
	}
}
func (s *dialogSkin) brush(dc, color uintptr) uintptr {
	dcBrushColor.Call(dc, color)
	brush, _, _ := getStock.Call(18) // DC_BRUSH
	return brush
}
func (s *dialogSkin) area(dc uintptr, b bounds, color uintptr) {
	fillBox.Call(dc, uintptr(unsafe.Pointer(&b)), s.brush(dc, color))
}
func (s *dialogSkin) box(dc uintptr, b bounds, radius int, fill, stroke uintptr) {
	brush := s.brush(dc, fill)
	pen, _, _ := getStock.Call(19) // DC_PEN
	selectGDI.Call(dc, pen)
	dcPenColor.Call(dc, stroke)
	selectGDI.Call(dc, brush)
	diameter := uintptr(s.px(2 * radius))
	roundedRect.Call(dc, uintptr(b.x), uintptr(b.y), uintptr(b.r), uintptr(b.b), diameter, diameter)
}
func (b bounds) inset(x, y int32) bounds { return bounds{b.x + x, b.y + y, b.r - x, b.b - y} }
func (s *dialogSkin) line(dc uintptr, r bounds, font, color uintptr, caption string, center bool) {
	if r.r <= r.x || r.b <= r.y || caption == "" {
		return
	}
	p, err := windows.UTF16FromString(caption)
	if err != nil {
		return
	}
	selectGDI.Call(dc, font)
	dcTextColor.Call(dc, color)
	dcTextMode.Call(dc, 1)   // TRANSPARENT
	flags := uintptr(0x8824) // DT_END_ELLIPSIS | DT_NOPREFIX | DT_SINGLELINE | DT_VCENTER
	if center {
		flags |= 1
	}
	drawText.Call(dc, uintptr(unsafe.Pointer(&p[0])), uintptr(len(p)-1), uintptr(unsafe.Pointer(&r)), flags)
}
func (s *dialogSkin) button(v drawItem, label string, accent bool) {
	fill, ink, stroke := s.paper, s.ink, s.edge
	if accent {
		fill, ink, stroke = s.teal, s.accentInk, s.teal
	}
	if v.state&1 != 0 {
		fill, ink, stroke = s.pressed, s.accentInk, s.pressed
	} // ODS_SELECTED
	if v.state&4 != 0 {
		fill, ink, stroke = s.soft, s.faint, s.edge
	} // ODS_DISABLED
	r := v.rect.inset(s.px(2), s.px(2))
	if v.state&0x10 != 0 && v.state&0x200 == 0 { // ODS_FOCUS without ODS_NOFOCUSRECT
		s.box(v.dc, v.rect, 9, s.paper, s.teal)
	}
	s.box(v.dc, r, 7, fill, stroke)
	s.line(v.dc, r, s.bold, ink, label, true)
}
func (s *dialogSkin) input(v drawItem, field uintptr, invalid bool) {
	stroke := s.edge
	focus, _, _ := focusWindow.Call()
	if focus == child(s.hwnd, field) {
		stroke = s.teal
	}
	if invalid {
		stroke = s.alert
	}
	s.box(v.dc, v.rect, 7, s.paper, stroke)
	if focus == child(s.hwnd, field) {
		s.box(v.dc, v.rect.inset(1, 1), 6, s.paper, stroke)
	}
}

// Draw only the frame in the parent background, behind real native EDIT
// children. No overlapping decorative STATIC can cover text or intercept IME.
func (s *dialogSkin) edit(id uintptr, x, y, w int) {
	s.fields = append(s.fields, entryFrame{id, bounds{s.px(x), s.px(y), s.px(x + w), s.px(y + 40)}})
	padding := 12
	if id == devicesQuery {
		padding = 42
	}
	s.place(id, x+padding, y+10, w-padding-12, 21)
}
func (s *dialogSkin) background(dc uintptr) {
	saved, _, _ := saveDC.Call(dc)
	if saved == 0 {
		return
	}
	defer restoreDC.Call(dc, saved)
	var r bounds
	clientBounds.Call(s.hwnd, uintptr(unsafe.Pointer(&r)))
	s.area(dc, r, s.paper)
	for _, field := range s.fields {
		s.input(drawItem{dc: dc, rect: field.rect}, field.id, s.invalid == field.id)
		if field.id == devicesQuery {
			x, y := field.rect.x+s.px(12), field.rect.y+s.px(12)
			lens := bounds{x, y, x + s.px(14), y + s.px(14)}
			s.box(dc, lens, 7, s.muted, s.muted)
			s.box(dc, lens.inset(s.px(2), s.px(2)), 6, s.paper, s.paper)
			for i := s.px(11); i < s.px(17); i++ {
				s.area(dc, bounds{x + i - 1, y + i - 1, x + i + s.px(2), y + i + s.px(2)}, s.muted)
			}
		}
	}
}

func (s *dialogSkin) handle(msg, w, l uintptr, custom func(drawItem) bool) uintptr {
	switch msg {
	case 0x14: // WM_ERASEBKGND
		if s.hwnd != 0 && w != 0 {
			s.background(w)
			return 1
		}
	case wmDestroy:
		s.close()
	case 0x133, 0x134, 0x136, 0x138: // WM_CTLCOLOR{EDIT,LISTBOX,DLG,STATIC}
		if s.hwnd != 0 {
			dcBackground.Call(w, s.paper)
			dcTextColor.Call(w, s.ink)
			return s.brush(w, s.paper)
		}
	case wmDrawItem:
		if s.hwnd == 0 {
			return 0
		}
		v, ok := drawInfo(s.hwnd, w, l)
		if !ok {
			return 0
		}
		saved, _, _ := saveDC.Call(v.dc)
		if saved == 0 {
			return 0
		}
		defer restoreDC.Call(v.dc, saved)
		s.area(v.dc, v.rect, s.paper)
		switch w {
		case dialogMark:
			s.mark(v.dc, v.rect)
		case dialogHeading:
			s.line(v.dc, v.rect, s.heading, s.ink, enrollmentText(s.hwnd, w), false)
		case dialogIntro:
			s.line(v.dc, v.rect, s.small, s.muted, enrollmentText(s.hwnd, w), false)
		default:
			if custom != nil && custom(v) {
				return 1
			}
			if v.kind != 4 {
				return 0
			}
			s.button(v, enrollmentText(s.hwnd, w), w == 1)
		}
		return 1
	}
	return 0
}
func (s *dialogSkin) mark(dc uintptr, b bounds) {
	user32.NewProc("DrawIconEx").Call(dc, uintptr(b.x), uintptr(b.y), s.icon, uintptr(b.r-b.x), uintptr(b.b-b.y), 0, 0, 3)
}
