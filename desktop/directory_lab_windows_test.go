//go:build desktop && production && integration && wailslab && directorylab

package main

import (
	"context"
	"crypto/rand"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	winopts "github.com/wailsapp/wails/v2/pkg/options/windows"
	"github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/sys/windows"
)

// Run in a separate test process. Use a pinned non-activating test host,
// so CI can exercise z-order/layout without taking the user's focus.
type InlineLab struct {
	app      Desktop
	parent   atomic.Uintptr
	first    atomic.Pointer[devicePanel]
	original atomic.Pointer[directoryFrame]
}

func (lab *InlineLab) Inspect() Overview {
	d := &lab.app
	revision := rand.Text()
	s := controlState{state: "Running", node: "test-local", profile: "local", prefs: preferenceState{want: true},
		devices: []deviceLine{
			{id: "test-local", name: "aurora", state: "本机", addresses: "100.64.0.1"},
			{id: "test-peer", name: "studio", state: "在线", addresses: "100.64.0.2", activePath: "direct_ipv4"},
			{id: "test-offline", name: "studio", state: "离线", addresses: "100.64.0.3"},
			{id: "test-relay", name: "lab-server", state: "在线", addresses: "100.64.0.4", activePath: "derp"},
			{id: "test-unknown", name: "tablet", state: "在线", addresses: "100.64.0.5", activePath: "unknown"},
			{id: "test-former", name: "travel-laptop", state: "密钥过期", addresses: "100.64.0.6"},
		}}
	d.mu.Lock()
	d.last = &observation{state: s, at: time.Now(), revision: revision}
	d.mu.Unlock()
	d.refreshDirectory()
	out := Overview{At: time.Now().UTC(), LocalName: "aurora"}
	out.Platform.WindowsBuild = 26100
	out.Platform.X64Baseline = true
	out.Platform.NativeArch = "amd64"
	out.Platform.BinaryArch = "amd64"
	out.Platform.WintunDigest = "match"
	out.Platform.Signature = "verified_cached"
	out.Service.State = "running"
	out.Service.Location = "companion"
	five, three, one := 5, 3, 1
	out.Network = Network{State: "Running", Peers: &five, Online: &three, Offline: &one, Expired: &one, Active: &three}
	out.Network.Paths = &Paths{Direct4: 1, DERP: 1, Unknown: 1}
	out.Connections = inlineLabConnections(s, out.Network, out.At)
	out.Controls = s.view()
	out.Controls.Revision = revision
	return out
}

// Exercise the real Go projection and Wails JSON boundary before navigating
// away. The next page must not retain even these synthetic connection labels.
func inlineLabConnections(s controlState, n Network, at time.Time) *ConnectionView {
	const direct, relay = protocol.PathTypeDirectIPv4, protocol.PathTypeDERP
	p := protocol.CorePeer{Generation: 1, Selected: direct, Paths: map[protocol.PathType]protocol.PathCounters{}}
	for _, path := range protocol.CorePaths() {
		p.Paths[path] = protocol.PathCounters{}
	}
	f := full.Frame{Self: string(s.node), Source: "mc-" + strings.Repeat("a", 32), Revision: ingest.WindowsFullRevision,
		Peers: map[string]protocol.CorePeer{"test-peer": p}}
	prev := protocol.PathTypeUnknown
	for i, next := range []protocol.PathType{relay, direct, relay, direct} {
		age := time.Duration([]int{80, 73, 9, 3}[i]) * time.Second
		f.Cursor++
		f.Events = append(f.Events, full.Change{Peer: "test-peer", Sequence: f.Cursor, Initial: i == 0,
			At: at.Add(-age), AgeNS: int64(age), Previous: prev, Current: next})
		prev = next
	}
	s.links = &linkSample{at: at, network: n, frame: f}
	for _, device := range s.devices {
		if device.activePath != "" {
			s.links.links = append(s.links.links, observedLink{id: device.id,
				row: ConnectionRow{Name: device.name, Path: device.activePath, Active: true, Online: true}})
		}
	}
	v, _ := new(linkHistory).collect(s, nil, true)
	return v
}

func (lab *InlineLab) Directory(revision string, x, y, w, h, vw, vh int) string {
	return lab.app.positionDirectory(revision, directoryRect{x, y, w, h, vw, vh}, func(context.Context) uintptr { return lab.parent.Load() })
}

func (lab *InlineLab) check(owner uintptr, step string) string {
	d := &lab.app
	d.mu.Lock()
	panel := d.panel
	d.mu.Unlock()
	if panel == nil {
		return "missing"
	}
	h := panel.hwnd.Load()
	if h == 0 || panel.ctx.Err() != nil {
		return "panel retired"
	}
	if root, _, _ := user32.NewProc("GetAncestor").Call(h, 2); root != owner {
		return "owner"
	}
	if enabled, _, _ := user32.NewProc("IsWindowEnabled").Call(owner); enabled == 0 {
		return "modal"
	}
	if visible, _, _ := windowVisible.Call(h); visible == 0 {
		return "invisible"
	}
	var host, box bounds
	windowBounds.Call(owner, uintptr(unsafe.Pointer(&host)))
	windowBounds.Call(h, uintptr(unsafe.Pointer(&box)))
	if box.x < host.x || box.y < host.y || box.b > host.b || box.r > host.r || box.r-box.x < 290 || box.b-box.y < 184 {
		return "clipped"
	}
	// Verify this is the top child at the card centre, not behind WebView2.
	pt := point{X: (box.x + box.r) / 2, Y: (box.y + box.b) / 2}
	if ok, _, _ := user32.NewProc("ScreenToClient").Call(owner, uintptr(unsafe.Pointer(&pt))); ok == 0 {
		return "position"
	}
	xy := uintptr(uint32(pt.X)) | uintptr(uint32(pt.Y))<<32
	if hit, _, _ := user32.NewProc("ChildWindowFromPointEx").Call(owner, xy, 7); hit != h {
		return "covered"
	}
	list := child(h, devicesRows)
	if n, _, _ := nativeSend.Call(list, 0x18b, 0, 0); n != 6 {
		return "rows"
	}
	var area bounds
	row, _, _ := nativeSend.Call(list, 0x1a1, 0, 0)
	if ok, _, _ := clientBounds.Call(list, uintptr(unsafe.Pointer(&area))); ok == 0 || int32(row) <= 0 {
		return "empty list bounds"
	}
	if shown := int(area.b) / int(row); shown < 6 {
		if style, _, _ := user32.NewProc("GetWindowLongW").Call(list, ^uintptr(15)); style&0x00200000 == 0 {
			return "missing scrollbar"
		}
		if step == "check" {
			nativeSend.Call(list, 0x115, 7, 0)
			if top, _, _ := nativeSend.Call(list, 0x18e, 0, 0); int(top)+shown != 6 {
				return "last row inaccessible"
			}
			nativeSend.Call(list, 0x115, 6, 0)
		}
	}
	switch step {
	case "check":
		lab.first.Store(panel)
		lab.original.Store(panel.view.Load())
		if row, _, _ := nativeSend.Call(list, listSelect, 2, 0); row != 2 {
			return "initial selection"
		}
		// LB_SETCURSEL is silent. Simulate the corresponding notification
		// a mouse/keyboard user generates so copy targets and labels update.
		nativeSend.Call(h, wmCommand, devicesRows|(1<<16), list)
	case "reopened":
		old := lab.first.Load()
		if old == nil || panel == old || old.hwnd.Load() != 0 || old.view.Load() != nil {
			return "reused retired panel"
		}
	case "refreshed", "collapsed":
		if panel != lab.first.Load() || panel.view.Load() == lab.original.Load() {
			return "stale or replaced panel"
		}
		if row, _, _ := nativeSend.Call(list, listCurrent, 0, 0); row != 2 || !strings.Contains(enrollmentText(h, devicesInfo), "studio") {
			return "selection lost"
		}
	}
	return "ready"
}

func TestWailsInlineDirectory(t *testing.T) {
	root, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		t.Fatal(err)
	}
	title := "Observer inline test " + rand.Text()
	lab := &InlineLab{}
	done := make(chan struct{})
	result := make(chan string, 1)
	var once sync.Once
	profile := filepath.Join(t.TempDir(), "test-webview")
	cfg := &options.App{
		Title: title, Width: 1080, Height: 770, StartHidden: true,
		AssetServer: &assetserver.Options{Assets: root},
		Windows:     &winopts.Options{Theme: winopts.Light, WebviewUserDataPath: profile},
		Bind:        []interface{}{lab},
		OnStartup: func(ctx context.Context) {
			lab.app.start(ctx)
			go func() {
				select {
				case <-done:
					return
				case <-time.After(25 * time.Second):
					runtime.Quit(ctx)
				}
			}()
		},
		OnBeforeClose: func(ctx context.Context) bool { return lab.app.deferDirectoryClose(ctx, runtime.Quit) },
		OnShutdown:    func(ctx context.Context) { lab.app.stop(ctx); close(done) },
		OnDomReady: func(ctx context.Context) {
			once.Do(func() {
				report := func(v string) {
					select {
					case result <- v:
						runtime.Quit(ctx)
					default:
					}
				}
				class, name := windows.StringToUTF16Ptr("wailsWindow"), windows.StringToUTF16Ptr(title)
				hwnd, _, _ := user32.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(name)))
				var pid uint32
				if _, e := windows.GetWindowThreadProcessId(windows.HWND(hwnd), &pid); hwnd == 0 || e != nil || pid != windows.GetCurrentProcessId() {
					report("test parent")
					return
				}
				// Move only this process's ephemeral test window off screen before
				// showing it. No other window is enumerated, accessed or driven.
				off := ^uintptr(29999)
				if ok, _, _ := positionWindow.Call(hwnd, 0, off, off, 0, 0, 0x51); ok == 0 {
					report("show")
					return
				}
				// Check the actual foreground rule separately before attaching
				// to our pinned synthetic parent. No other window is eligible.
				if directoryParent(ctx) != 0 || windows.GetForegroundWindow() == windows.HWND(hwnd) {
					report("inactive host admitted")
					return
				}
				lab.parent.Store(hwnd)
				runtime.EventsOn(ctx, "inline-lab", func(data ...interface{}) {
					if len(data) != 1 {
						report("shape")
						return
					}
					switch data[0] {
					case "check", "refreshed", "collapsed", "reopened":
						if stage := lab.check(hwnd, data[0].(string)); stage != "ready" {
							report(stage)
							return
						}
						runtime.EventsEmit(ctx, "inline-checked", data[0])
					case "gone":
						lab.app.mu.Lock()
						p := lab.app.panel
						lab.app.mu.Unlock()
						if p == nil {
							report("no directory")
							return
						}
						select {
						case <-p.done:
							if p.hwnd.Load() != 0 || p.view.Load() != nil {
								report("stale")
								return
							}
						case <-time.After(3 * time.Second):
							report("expiry")
							return
						}
						runtime.EventsEmit(ctx, "inline-checked", "gone")
					case "exit":
						if stage := lab.check(hwnd, "reopened"); stage != "ready" {
							report(stage)
							return
						}
						report("complete")
					case "binding", "navigation", "timeline", "events", "minute", "devices", "unavailable", "bounds", "inactive", "loading", "refresh", "collapse", "help", "leak", "reopen":
						report(data[0].(string))
					default:
						report("unexpected result")
					}
				})
				runtime.WindowExecJS(ctx, `(async()=>{
       let step='binding'
       const wait=async f=>{for(let i=0;i<100;i++){if(f())return true;await new Promise(r=>setTimeout(r,50))}return false}
       const send=key=>window.runtime.EventsEmit('inline-lab',key)
       const check=key=>new Promise(ok=>{window.runtime.EventsOnce('inline-checked',ok);send(key)})
       try {
        if(!await wait(()=>document.querySelector('main .actions button') && window.go?.main?.InlineLab))return
        window.go.main.Desktop=window.go.main.InlineLab
        document.querySelector('main .actions button').click()
        step='navigation'
        if(!await wait(()=>document.querySelector('nav button:nth-child(3)')&&!document.querySelector('main .actions button').disabled))return
        document.querySelector('nav button:nth-child(2)').click()
        step='timeline'
        if(!await wait(()=>document.querySelector('.switch-count')?.textContent.trim()==='3 次切换'))return
        document.querySelector('.pills button:last-child').click()
        step='events'
        if(!await wait(()=>[...document.querySelectorAll('.event-kind')].map(el=>el.textContent.trim()).join('/')==='恢复直连/转为中继/首次建立直连'))return
        document.querySelector('.event-row').click()
        step='minute'
        if(!await wait(()=>document.querySelector('.minute-info')?.textContent.includes('2 次切换 · IPv4 直连 → DERP 中继 → IPv4 直连')))return
        document.querySelector('nav button:nth-child(3)').click()
        const card=()=>document.querySelector('.native-directory')
        step='devices'
        if(!await wait(()=>card()?.dataset.state==='ready')){step=card()?.dataset.state??step;return}
        if(document.body.textContent.includes('studio')||document.body.textContent.includes('100.64.0.')){step='leak';return}
        await check('check')
        step='refresh'
        const original=card()
        const binding=window.go.main.Desktop.Directory
        let updated=false
        window.go.main.Desktop.Directory=async(...args)=>{
          const status=await binding(...args)
          if(status==='ready')updated=true
          return status
        }
        document.querySelector('main .actions button').click()
        if(!await wait(()=>updated && card()===original && original.dataset.state==='ready'))return
        await check('refreshed')
        step='collapse'
        const width=card().offsetWidth
        document.querySelector('.collapse').click()
        if(!await wait(()=>card().offsetWidth>width))return
        await new Promise(r=>setTimeout(r,350))
        await check('collapsed')
        step='help'
        document.querySelector('nav button:last-child').click()
        if(!await wait(()=>!card()&&document.querySelector('.help-topics')))return
        step='reopen'
        document.querySelector('nav button:nth-child(3)').click()
        if(!await wait(()=>card()?.dataset.state==='ready'))return
        await check('reopened')
        step='help'
        document.querySelector('nav button:last-child').click()
        if(!await wait(()=>!card()&&document.querySelector('.help-topics')))return
        await check('gone')
        // Quit with a live child as a user can do from the notification
        // area. The native message loop must drain before Wails closes.
        step='reopen'
        document.querySelector('nav button:nth-child(3)').click()
        if(!await wait(()=>card()?.dataset.state==='ready'))return
        step='exit'
       }finally{send(step)}
    })()`)
			})
		},
	}
	finished := make(chan error, 1)
	invokeUI <- func() { finished <- wails.Run(cfg) }
	if <-finished != nil {
		t.Fatal("WebView2 startup")
	}
	until := time.Now().Add(6 * time.Second)
	for os.RemoveAll(profile) != nil {
		if time.Now().After(until) {
			t.Fatal("private test profile still in use")
		}
		time.Sleep(100 * time.Millisecond)
	}
	select {
	case s := <-result:
		if s != "complete" {
			t.Fatalf("inline surface failed at %s", s)
		}
	default:
		t.Fatal("no inline callback")
	}
	lab.app.mu.Lock()
	last := lab.app.panel
	lab.app.mu.Unlock()
	if last == nil {
		t.Fatal("no child was attached before exit")
	}
	select {
	case <-last.done:
		if last.hwnd.Load() != 0 || last.view.Load() != nil {
			t.Fatal("native panel survived main window")
		}
	default:
		t.Fatal("parent closed before child completed shutdown")
	}
}
