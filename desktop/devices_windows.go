package main

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"golang.org/x/sys/windows"
)

const (
	devicesQuery = 501 + iota
	devicesRows
	devicesInfo
	devicesIPv4
	devicesIPv6
	devicesEmpty
	devicesFilter
)
const (
	listCurrent = 0x188
	listSelect  = 0x186
	listTop     = 0x197
	rowHeight   = 54
)

var (
	deviceFilters   = [...]string{"全部", "本机", "在线", "离线", "密钥过期", "活跃"}
	directoryProc   = windows.NewCallback(devicesProc)
	activeDirectory atomic.Pointer[deviceDirectory]
)

type deviceDirectory struct {
	panel       *devicePanel
	applied     *directoryFrame
	position    bounds
	initialized bool
	ctx         context.Context
	skin        dialogSkin
	devices     []deviceLine
	visible     []int
	filter      int
	copying     func(uintptr, string) bool
	feedback    string
}

// Keep the original rows immutable while the user filters. Selection is a
// row index, never a display name, since names need not be unique.
func (d *deviceDirectory) filterRows(query string) []int {
	if d.filter < 0 || d.filter >= len(deviceFilters) {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(query))
	filter := deviceFilters[d.filter]
	rows := make([]int, 0, len(d.devices))
	for i, row := range d.devices {
		if filter == "活跃" {
			if row.activePath == "" {
				continue
			}
		} else if d.filter != 0 && row.state != filter {
			continue
		}
		if q == "" || strings.Contains(strings.ToLower(row.name), q) || strings.Contains(row.addresses, q) ||
			strings.Contains(strings.ToLower(row.activityLabel()), q) {
			rows = append(rows, i)
		}
	}
	return rows
}

func (v deviceLine) activityLabel() string {
	hop := ""
	if v.relayName != "" && v.activePath.ValidRelayName(v.relayName) {
		hop = " · " + v.relayName
	}
	switch v.activePath {
	case protocol.PathTypeDirectIPv4:
		return "活跃 · IPv4 直连"
	case protocol.PathTypeDirectIPv6:
		return "活跃 · IPv6 直连"
	case protocol.PathTypePeerRelay:
		return "活跃 · 设备中继" + hop
	case protocol.PathTypeDERP:
		return "活跃 · DERP 中继" + hop
	case protocol.PathTypeUnknown:
		return "活跃 · 路径未确认"
	}
	return ""
}

func deviceIP(line deviceLine, v6 bool) string {
	for _, part := range strings.Fields(line.addresses) {
		ip, err := netip.ParseAddr(part)
		if err == nil && !ip.Is4In6() && ip.Zone() == "" && ip.Is6() == v6 && protocol.IsTailnetIP(ip) {
			return ip.String()
		}
	}
	return ""
}

func directoryTemplate() []uint16 {
	// DS_CONTROL | DS_SETFONT, WS_CHILD | WS_CLIPSIBLINGS | WS_CLIPCHILDREN.
	// Never create or reparent a top-level window, even during initial layout.
	b := newTemplate("设备清单")
	b[0], b[1], b[3] = 0x0440, 0x4600, 1 // WS_EX_CONTROLPARENT
	b.item(nativeEdit, devicesQuery, textEntry, "")
	for i, name := range deviceFilters {
		b.item(nativeButton, uint16(devicesFilter+i), drawButton, name)
	}
	// LBS_NOTIFY | LBS_OWNERDRAWFIXED | LBS_HASSTRINGS | LBS_NOINTEGRALHEIGHT
	// Expose real item names to screen readers. System scrolling and keyboard
	// navigation work even with hundreds of peers.
	b.item(nativeList, devicesRows, nativeVisible|nativeTab|0x00200000|0x151, "")
	b.item(nativeLabel, devicesEmpty, drawLabel&^nativeVisible, "没有匹配的设备，请更改搜索内容或筛选条件")
	b.item(nativeLabel, devicesInfo, drawLabel, "")
	b.item(nativeButton, devicesIPv4, drawButton, "复制 IPv4")
	b.item(nativeButton, devicesIPv6, drawButton, "复制 IPv6")
	return b
}

func (d *deviceDirectory) layout(w, h int32) bool {
	s := &d.skin
	width, height := int(w)*96/s.dpi, int(h)*96/s.dpi
	if width < 290 || height < 184 {
		return false
	}
	s.fields = nil
	s.cue(devicesQuery, "搜索名称、地址或路径")
	x, y, search := width-414, 1, width-428
	if width < 640 {
		x, y, search = 0, 47, width
	}
	s.edit(devicesQuery, 0, 1, search)
	unit := min(62, (width-42)/6)
	for i, name := range deviceFilters {
		button := unit
		if name == "密钥过期" {
			button += 32
		}
		s.place(uintptr(devicesFilter+i), x, y, button, 38)
		x += button + 2
	}
	top, bottom := y+49, height-49
	if bottom-top < rowHeight {
		top = y + 40
		bottom = height - 42
	}
	if bottom-top < rowHeight {
		return false
	}
	// Use whole rows at the current DPI. A partly drawn address below the
	// last complete row is easily mistaken for the selected device.
	available := s.px(bottom) - s.px(top)
	rows := max(1, available/s.px(rowHeight))
	rowPixels := min(s.px(64), available/rows)
	// The list box computes its scrollbar page in WM_SIZE. Setting the
	// item height afterwards leaves the first frame using the font's
	// line height until the user resizes the window.
	list := child(s.hwnd, devicesRows)
	s.font(devicesRows, s.regular)
	if result, _, _ := nativeSend.Call(list, 0x1a0, 0, uintptr(rowPixels)); int32(result) == -1 { // LB_SETITEMHEIGHT
		return false
	}
	if ok, _, _ := positionWindow.Call(list, 0, 0, uintptr(s.px(top)), uintptr(s.px(width)), uintptr(rowPixels*rows), 0x14); ok == 0 {
		return false
	}
	s.place(devicesEmpty, 0, top, width, bottom-top)
	copyWidth := min(108, (width-102)/2)
	s.place(devicesInfo, 0, height-40, width-2*copyWidth-12, 40)
	s.place(devicesIPv4, width-2*copyWidth-6, height-40, copyWidth, 40)
	s.place(devicesIPv6, width-copyWidth, height-40, copyWidth, 40)
	redraw(s.hwnd)
	return true
}

func (d *deviceDirectory) pick() int {
	row, _, _ := nativeSend.Call(child(d.skin.hwnd, devicesRows), listCurrent, 0, 0)
	if row >= uintptr(len(d.visible)) {
		return -1
	}
	return d.visible[row]
}

func (d *deviceDirectory) report(msg string) {
	hwnd := d.skin.hwnd
	idx := d.pick()
	var v deviceLine
	if idx >= 0 {
		v = d.devices[idx]
	}
	for _, id := range []uintptr{devicesIPv4, devicesIPv6} {
		on := uintptr(0)
		if deviceIP(v, id == devicesIPv6) != "" {
			on = 1
		}
		enableWindow.Call(child(hwnd, id), on)
	}
	d.feedback = msg
	if msg == "" {
		msg = fmt.Sprintf("共 %d 台", len(d.devices))
		if len(d.visible) != len(d.devices) {
			msg = fmt.Sprintf("匹配 %d / %d 台", len(d.visible), len(d.devices))
		}
		if idx >= 0 {
			msg += "   ·   " + v.name
			if v.activePath == protocol.PathTypeDERP || v.activePath == protocol.PathTypePeerRelay {
				if v.relayName != "" {
					msg += "   ·   中继 " + v.relayName
				} else {
					msg += "   ·   中继名称未确认"
				}
			}
		}
	}
	setCaption(hwnd, devicesInfo, msg)
	redraw(child(hwnd, devicesInfo))
}

// Rebuild only the filtered indices and the list box. Never query the VPN,
// send events or acquire a new observation from a paint or search callback.
func (d *deviceDirectory) anchors() (string, string) {
	var selected, anchor string
	if i := d.pick(); i >= 0 {
		selected = d.devices[i].id
	}
	top, _, _ := nativeSend.Call(child(d.skin.hwnd, devicesRows), 0x18e, 0, 0) // LB_GETTOPINDEX
	if top < uintptr(len(d.visible)) {
		anchor = d.devices[d.visible[top]].id
	}
	return selected, anchor
}

func (d *deviceDirectory) rebuild() bool {
	selected, _ := d.anchors()
	return d.populate(selected, "", true)
}

func (d *deviceDirectory) populate(old, anchor string, interactive bool) bool {
	h := d.skin.hwnd
	list := child(h, devicesRows)
	nativeSend.Call(list, 0xb, 0, 0)   // WM_SETREDRAW
	nativeSend.Call(list, 0x184, 0, 0) // LB_RESETCONTENT
	d.visible = d.filterRows(enrollmentText(h, devicesQuery))
	// A background refresh must not silently redirect Copy to another
	// device when a peer disappears, even when their labels are identical.
	selected, top := -1, -1
	if interactive {
		selected = 0
	}
	for row, i := range d.visible {
		if old != "" && d.devices[i].id == old {
			selected = row
		}
		if anchor != "" && d.devices[i].id == anchor {
			top = row
		}
		v := d.devices[i]
		title := v.name + "  " + v.state + "  " + v.addresses
		if activity := v.activityLabel(); activity != "" {
			title += "  " + activity
		}
		label, err := windows.UTF16PtrFromString(title)
		if err != nil {
			return false
		}
		n, _, _ := nativeSend.Call(list, 0x180, 0, uintptr(unsafe.Pointer(label))) // LB_ADDSTRING
		if n != uintptr(row) {
			return false
		}
	}
	nativeSend.Call(list, listSelect, uintptr(selected), 0)
	if top < 0 {
		top = max(0, selected-2)
	}
	nativeSend.Call(list, listTop, uintptr(top), 0)
	nativeSend.Call(list, 0xb, 1, 0)
	a, b := uintptr(5), uintptr(0)
	if len(d.visible) == 0 {
		a, b = b, a
	}
	enrollShow.Call(list, a)
	enrollShow.Call(child(h, devicesEmpty), b)
	redraw(list)
	for i := range deviceFilters {
		redraw(child(h, uintptr(devicesFilter+i)))
	}
	d.report("")
	return true
}

func (d *deviceDirectory) copy(h uintptr, v6 bool) {
	selected := d.pick()
	if d.ctx.Err() != nil || selected < 0 || selected >= len(d.devices) {
		return
	}
	ip := deviceIP(d.devices[selected], v6)
	if ip == "" || d.copying == nil {
		return
	}
	if p := d.panel; p != nil {
		frame := p.view.Load()
		if frame == nil || !time.Now().Before(frame.until) || selected >= len(frame.rows) ||
			d.devices[selected] != frame.rows[selected] || h != p.hwnd.Load() || p.ctx.Err() != nil {
			d.report("清单已更新，请重新选择")
			return
		}
		h = p.parent
	}
	if !d.copying(h, ip) {
		d.report("复制失败，请稍后再试")
		return
	}
	version := "IPv4"
	if v6 {
		version = "IPv6"
	}
	d.report("已复制 " + version + "   ·   " + d.devices[selected].name)
}

func (d *deviceDirectory) draw(v drawItem) bool {
	s := &d.skin
	id := uintptr(v.id)
	switch id {
	case devicesRows:
		if v.kind != 2 || int(v.index) >= len(d.visible) {
			return true
		}
		line := d.devices[d.visible[v.index]]
		dc, r := v.dc, v.rect
		selected := v.state&1 != 0
		fill := s.paper
		if selected {
			fill = s.wash
		}
		border := fill
		if v.state&0x10 != 0 && v.state&0x200 == 0 {
			border = s.teal
		}
		s.box(dc, r.inset(s.px(2), 1), 9, fill, border)
		if selected {
			x := r.x + s.px(4)
			s.box(dc, bounds{x, r.y + s.px(10), x + s.px(3), r.b - s.px(10)}, 2, s.teal, s.teal)
		}
		middle := (r.y + r.b) / 2
		text := bounds{r.x + s.px(12), r.y + s.px(5), r.r - s.px(106), middle}
		if r.r-r.x >= s.px(370) {
			// Leave room for the address at smaller widths.
			left := r.x + s.px(17)
			icon := s.muted
			if selected {
				icon = s.teal
			}
			frame := bounds{left, middle - s.px(10), left + s.px(22), middle + s.px(6)}
			s.box(dc, frame, 3, icon, icon)
			s.box(dc, frame.inset(s.px(2), s.px(2)), 1, fill, fill)
			s.area(dc, bounds{left + s.px(10), middle + s.px(6), left + s.px(12), middle + s.px(9)}, icon)
			s.area(dc, bounds{left + s.px(5), middle + s.px(9), left + s.px(17), middle + s.px(11)}, icon)
			text.x = r.x + s.px(54)
		}
		badge := bounds{r.r - s.px(94), middle - s.px(13), r.r - s.px(12), middle + s.px(13)}
		if activity := line.activityLabel(); activity != "" {
			tint := s.teal
			switch line.activePath {
			case protocol.PathTypeUnknown:
				tint = s.muted
			case protocol.PathTypePeerRelay, protocol.PathTypeDERP:
				tint = s.amber
			}
			area := bounds{badge.x - s.px(152), badge.y, badge.x - s.px(8), badge.b}
			if line.relayName != "" {
				area.x -= s.px(94)
			}
			if r.r-r.x < s.px(540) {
				badge.y, badge.b = r.y+s.px(4), middle
				area = bounds{r.r - s.px(134), middle, r.r - s.px(4), r.b - s.px(4)}
				if line.relayName != "" {
					area.x = max(r.x+s.px(124), area.x-s.px(94))
				}
			}
			s.line(dc, area, s.small, tint, activity, true)
			text.r = area.x - s.px(4)
		}
		s.line(dc, text, s.bold, s.ink, line.name, false)
		text.y, text.b = middle, r.b-s.px(5)
		s.line(dc, text, s.small, s.muted, line.addresses, false)
		ink, wash := s.muted, s.soft
		switch line.state {
		case "本机", "在线":
			ink, wash = s.teal, s.wash
			if selected {
				wash = s.paper
			}
		case "密钥过期":
			ink, wash = s.amber, s.warning
		}
		s.box(dc, badge, 12, wash, wash)
		s.line(dc, badge, s.small, ink, line.state, true)
	case devicesInfo:
		ink := s.muted
		if d.feedback != "" {
			ink = s.teal
		}
		s.line(v.dc, v.rect, s.small, ink, enrollmentText(s.hwnd, id), false)
	case devicesEmpty:
		s.box(v.dc, v.rect, 10, s.soft, s.soft)
		s.line(v.dc, v.rect, s.regular, s.muted, enrollmentText(s.hwnd, id), true)
	default:
		if id < devicesFilter || id >= devicesFilter+uintptr(len(deviceFilters)) {
			return false
		}
		s.button(v, deviceFilters[id-devicesFilter], id-devicesFilter == uintptr(d.filter))
	}
	return true
}

func devicesProc(hwnd, msg, w, l uintptr) uintptr {
	d := activeDirectory.Load()
	if d == nil {
		return 0
	}
	switch msg {
	case wmInitDialog:
		d.initialized = d.skin.init(hwnd) && d.rebuild()
		return 0 // Keep focus in the main window when navigating.
	case wmCommand:
		id, action := w&0xffff, w>>16
		switch {
		case id == 2 && action == 0:
			// Escape clears the query, it must never close the main window.
			setCaption(hwnd, devicesQuery, "")
			return 1
		case id == devicesQuery && (action == 0x100 || action == 0x200):
			redraw(hwnd)
			return 1
		case id == devicesRows && action == 1: // LBN_SELCHANGE
			d.report("")
			return 1
		case id == devicesQuery && action == 0x300: // EN_CHANGE
			if d.rebuild() {
				return 1
			}
		case id >= devicesFilter && id < devicesFilter+uintptr(len(deviceFilters)) && action == 0:
			d.filter = int(id - devicesFilter)
			if d.rebuild() {
				return 1
			}
		case (id == devicesIPv4 || id == devicesIPv6) && action == 0 && l == child(hwnd, id):
			d.copy(hwnd, id == devicesIPv6)
			return 1
		default:
			return 0
		}
	case wmTimer, directoryUpdate:
		if d.panel == nil || d.placeFrame() {
			return 0
		}
	case wmClose:
		// A child window cannot approve or cancel any other native action.
	case wmDestroy:
		if d.panel != nil && d.panel.hwnd.Load() == hwnd {
			d.panel.cancel()
			// Parent teardown can synchronously destroy the child (including
			// its timer) from inside GetMessage. Wake only this native thread
			// with WM_NULL. WM_QUIT could affect a subsequent Go thread user.
			post.Call(0, 0, 0, 0)
		}
		return d.skin.handle(msg, w, l, d.draw)
	default:
		return d.skin.handle(msg, w, l, d.draw)
	}
	if d.panel != nil {
		d.panel.cancel()
	}
	return 1
}

// Publish only one explicitly selected Tailnet IP after the native user
// gesture. First mark the clipboard for exclusion from Windows history and
// cloud sync. Do not read the clipboard, log its contents or trust a WebView.
func copyDeviceIP(hwnd uintptr, address string) (done bool) {
	ip, err := netip.ParseAddr(address)
	if err != nil || ip.Is4In6() || ip.Zone() != "" || !protocol.IsTailnetIP(ip) || uintptr(windows.GetForegroundWindow()) != hwnd || hwnd == 0 {
		return false
	}
	name := windows.StringToUTF16Ptr("ExcludeClipboardContentFromMonitorProcessing")
	exclude, _, _ := user32.NewProc("RegisterClipboardFormatW").Call(uintptr(unsafe.Pointer(name)))
	if exclude == 0 {
		return false
	}
	text, err := windows.UTF16FromString(ip.String())
	if err != nil {
		return false
	}
	if opened, _, _ := user32.NewProc("OpenClipboard").Call(hwnd); opened == 0 {
		return false
	}
	defer func() {
		if ok, _, _ := user32.NewProc("CloseClipboard").Call(); ok == 0 {
			done = false
		}
	}()
	if emptied, _, _ := user32.NewProc("EmptyClipboard").Call(); emptied == 0 {
		return false
	}
	return clipboardValue(exclude, []uint16{0, 0}) && clipboardValue(13, text) // CF_UNICODETEXT
}

func clipboardValue(format uintptr, chars []uint16) (transferred bool) {
	k := windows.NewLazySystemDLL("kernel32.dll")
	size := uintptr(len(chars) * 2)
	h, _, _ := k.NewProc("GlobalAlloc").Call(2, size) // GMEM_MOVEABLE
	if h == 0 {
		return false
	}
	defer func() {
		if !transferred {
			k.NewProc("GlobalFree").Call(h)
		}
	}()
	dst, _, _ := k.NewProc("GlobalLock").Call(h)
	if dst == 0 {
		return false
	}
	k.NewProc("RtlMoveMemory").Call(dst, uintptr(unsafe.Pointer(&chars[0])), size)
	k.NewProc("GlobalUnlock").Call(h)
	result, _, _ := user32.NewProc("SetClipboardData").Call(format, h)
	return result != 0
}
