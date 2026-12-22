package main

import (
	"context"
	"fmt"
	"net/netip"
	"runtime"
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
	deviceFilters   = [...]string{"全部", "本机", "在线", "离线", "密钥过期"}
	directoryProc   = windows.NewCallback(devicesProc)
	activeDirectory atomic.Pointer[deviceDirectory]
)

type deviceDirectory struct {
	ctx      context.Context
	skin     dialogSkin
	devices  []deviceLine
	visible  []int
	filter   int
	copying  func(uintptr, string) bool
	feedback string
}

// Keep the original rows immutable while the user filters. Selection is a
// row index, never a display name, since names need not be unique.
func (d *deviceDirectory) filterRows(query string) []int {
	if d.filter < 0 || d.filter >= len(deviceFilters) {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(query))
	rows := make([]int, 0, len(d.devices))
	for i, row := range d.devices {
		if d.filter != 0 && row.state != deviceFilters[d.filter] {
			continue
		}
		if q == "" || strings.Contains(strings.ToLower(row.name), q) || strings.Contains(row.addresses, q) {
			rows = append(rows, i)
		}
	}
	return rows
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

func directoryTemplate(devices []deviceLine, stamp time.Time) []uint16 {
	b := newTemplate("Tailnet Observer · 网络设备")
	b.heading("网络设备", fmt.Sprintf("共 %d 台   ·   本机在 %s 看到的设备和地址", len(devices), stamp.Local().Format("15:04:05")))
	b.item(nativeEdit, devicesQuery, textEntry, "")
	for i, name := range deviceFilters {
		b.item(nativeButton, uint16(devicesFilter+i), drawButton, name)
	}
	// LBS_NOTIFY | LBS_OWNERDRAWFIXED | LBS_HASSTRINGS | LBS_NOINTEGRALHEIGHT
	// Expose real item names to screen readers. System scrolling and keyboard
	// navigation work even with hundreds of peers.
	b.item(nativeList, devicesRows, nativeVisible|nativeTab|0x00200000|0xd1, "")
	b.item(nativeLabel, devicesEmpty, drawLabel&^nativeVisible, "没有匹配的设备，请更改搜索内容或筛选条件")
	b.item(nativeLabel, devicesInfo, drawLabel, "")
	b.item(nativeButton, devicesIPv4, drawButton, "复制 IPv4")
	b.item(nativeButton, devicesIPv6, drawButton, "复制 IPv6")
	b.item(nativeButton, 2, drawButton, "关闭")
	return b
}

func (d *deviceDirectory) layout() bool {
	s := &d.skin
	width := min(740, int((s.workArea().r-s.workArea().x)*96)/s.dpi-30)
	height := int((s.workArea().b-s.workArea().y)*96) / s.dpi
	rows := max(2, min(8, (height-296)/rowHeight))
	bottom := 146 + rows*rowHeight
	if width < 560 || !s.size(width, bottom+82, true) {
		return false
	}
	s.header(width)
	s.cue(devicesQuery, "搜索设备名、IPv4 或 IPv6")
	s.edit(devicesQuery, 24, 86, width-412)
	x := width - 374
	for i, w := range []int{62, 62, 62, 62, 94} {
		s.place(uintptr(devicesFilter+i), x, 86, w, 40)
		x += w + 2
	}
	s.place(devicesRows, 20, 146, width-40, rows*rowHeight)
	s.place(devicesEmpty, 24, 146, width-48, rows*rowHeight)
	s.place(devicesInfo, 24, bottom+18, width-370, 42)
	s.place(devicesIPv4, width-338, bottom+18, 108, 42)
	s.place(devicesIPv6, width-224, bottom+18, 108, 42)
	s.place(2, width-104, bottom+18, 82, 42)
	s.font(devicesRows, s.regular)
	result, _, _ := nativeSend.Call(child(s.hwnd, devicesRows), 0x1a0, 0, uintptr(s.px(rowHeight))) // LB_SETITEMHEIGHT
	return int32(result) != -1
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
		msg = fmt.Sprintf("显示 %d / %d 台", len(d.visible), len(d.devices))
		if idx >= 0 {
			msg += "   ·   " + v.name
		}
	}
	setCaption(hwnd, devicesInfo, msg)
	redraw(child(hwnd, devicesInfo))
}

// Rebuild only the filtered indices and the list box. Never query the VPN,
// send events or acquire a new observation from a paint or search callback.
func (d *deviceDirectory) rebuild() bool {
	h := d.skin.hwnd
	list := child(h, devicesRows)
	old := d.pick()
	nativeSend.Call(list, 0xb, 0, 0)   // WM_SETREDRAW
	nativeSend.Call(list, 0x184, 0, 0) // LB_RESETCONTENT
	d.visible = d.filterRows(enrollmentText(h, devicesQuery))
	selected := 0
	for row, i := range d.visible {
		if i == old {
			selected = row
		}
		v := d.devices[i]
		label, err := windows.UTF16PtrFromString(v.name + "  " + v.state + "  " + v.addresses)
		if err != nil {
			return false
		}
		n, _, _ := nativeSend.Call(list, 0x180, 0, uintptr(unsafe.Pointer(label))) // LB_ADDSTRING
		if n != uintptr(row) {
			return false
		}
	}
	nativeSend.Call(list, listSelect, uintptr(selected), 0)
	nativeSend.Call(list, listTop, uintptr(max(0, selected-2)), 0)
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
		// Monitor silhouette, including its stand.
		left := r.x + s.px(17)
		middle := (r.y + r.b) / 2
		icon := s.muted
		if selected {
			icon = s.teal
		}
		frame := bounds{left, middle - s.px(10), left + s.px(22), middle + s.px(6)}
		s.box(dc, frame, 3, icon, icon)
		s.box(dc, frame.inset(s.px(2), s.px(2)), 1, fill, fill)
		s.area(dc, bounds{left + s.px(10), middle + s.px(6), left + s.px(12), middle + s.px(9)}, icon)
		s.area(dc, bounds{left + s.px(5), middle + s.px(9), left + s.px(17), middle + s.px(11)}, icon)
		text := bounds{r.x + s.px(54), r.y + s.px(5), r.r - s.px(112), middle}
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
		badge := bounds{r.r - s.px(94), middle - s.px(13), r.r - s.px(12), middle + s.px(13)}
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
		if d.skin.init(hwnd) && d.layout() && d.rebuild() {
			return 1
		}
	case wmCommand:
		id, action := w&0xffff, w>>16
		switch {
		case id == 2 && action == 0:
			enrollClose.Call(hwnd, 2)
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
	case wmTimer:
		if d.ctx.Err() == nil {
			return 0
		}
	case wmClose:
		enrollClose.Call(hwnd, 2)
		return 1
	default:
		return d.skin.handle(msg, w, l, d.draw)
	}
	enrollClose.Call(hwnd, 0)
	return 1
}

func showDevices(ctx context.Context, list []deviceLine) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	parent, err := activeWindow(ctx)
	if err != nil || len(list) == 0 {
		return errControl
	}
	d := &deviceDirectory{ctx: ctx, devices: list, copying: copyDeviceIP}
	if !activeDirectory.CompareAndSwap(nil, d) {
		return errControl
	}
	defer activeDirectory.Store(nil)
	instance, _, _ := getModule.Call(0)
	b := directoryTemplate(list, time.Now())
	code, _, _ := enrollBox.Call(instance, uintptr(unsafe.Pointer(&b[0])), uintptr(parent), directoryProc, 0)
	runtime.KeepAlive(b)
	if ctx.Err() != nil || code != 2 {
		return errControl
	}
	return nil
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
