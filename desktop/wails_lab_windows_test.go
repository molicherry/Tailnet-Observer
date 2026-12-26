//go:build desktop && production && integration && wailslab

package main

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	goruntime "runtime"
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/wailsapp/go-webview2/webviewloader"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// Wails owns the initial Windows GUI thread. testing.T runs on a separate
// goroutine, so forward the app call to TestMain and keep the test deadline.
var invokeUI = make(chan func())

func TestMain(m *testing.M) {
	goruntime.LockOSThread()
	done := make(chan int, 1)
	go func() { done <- m.Run() }()
	for {
		select {
		case run := <-invokeUI:
			run()
		case exit := <-done:
			os.Exit(exit)
		}
	}
}

// TestWailsLocalBinding runs an invisible, temporary WebView2 instance
// without the tray. Report just success/failure back to the Go test. Never
// send node names or service paths to the test log.
func TestWailsLocalBinding(t *testing.T) {
	if v, err := webviewloader.GetAvailableCoreWebView2BrowserVersionString(""); err != nil || v == "" {
		t.Fatal("installed WebView2 required")
	}
	root, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		t.Fatal(err)
	}
	app := newDesktop()
	profile := filepath.Join(t.TempDir(), "private-webview")
	// The browser process can still be closing its handles after Wails
	// returned. Never touch the user's normal browser data directory.
	t.Cleanup(func() {
		deadline := time.Now().Add(8 * time.Second)
		for {
			err := os.RemoveAll(profile)
			if err == nil {
				time.Sleep(100 * time.Millisecond)
				if _, err := os.Lstat(profile); os.IsNotExist(err) {
					return
				}
			}
			if time.Now().After(deadline) {
				t.Error("temporary WebView2 directory still in use")
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	})
	started := make(chan struct{})
	stopped := make(chan struct{})
	result := make(chan string, 1)
	var once sync.Once
	cfg := &options.App{
		Title: "Observer Desktop test", Width: 1080, Height: 770, StartHidden: true,
		AssetServer: &assetserver.Options{Assets: root},
		Windows:     &windows.Options{Theme: windows.Light, WebviewUserDataPath: profile},
		DragAndDrop: &options.DragAndDrop{DisableWebViewDrop: true},
		Bind:        []interface{}{app},
		OnStartup: func(ctx context.Context) {
			app.start(ctx)
			close(started)
			go func() {
				select {
				case <-stopped:
					return
				case <-time.After(35 * time.Second):
					runtime.Quit(ctx)
				}
			}()
		},
		OnDomReady: func(ctx context.Context) {
			once.Do(func() {
				select {
				case <-started:
				case <-stopped:
					return
				}
				runtime.EventsOnce(ctx, "lab-result", func(data ...interface{}) {
					step := "callback"
					if len(data) == 1 {
						switch data[0] {
						case "dom", "binding", "inspect", "shape", "timestamp", "platform", "service", "versions", "network", "paths", "complete":
							step = data[0].(string)
						}
					}
					result <- step
					runtime.Quit(ctx)
				})
				runtime.WindowExecJS(ctx, `(async () => {
     let step = 'dom';
     try {
       for (let i = 0; i < 100 && (!document.querySelector('h1') || document.querySelector('.actions button:disabled')); i++) {
         await new Promise(resolve => setTimeout(resolve, 50));
       }
       if (document.querySelector('h1')?.textContent !== '本机概览') return;
       const logo = document.querySelector('.brand img')
       if (!logo || !logo.src || !new URL(logo.src).pathname.endsWith('.svg')) return;
       await logo.decode();
       if (logo.naturalWidth <= 0) return;
       const items = document.querySelectorAll('nav button');
       const visit = async (i, name) => {
         items[i].click();
         await new Promise(resolve => setTimeout(resolve, 0));
         return document.querySelectorAll('[data-page]').length === 1 &&
           document.querySelector('[data-page]').dataset.page === name &&
           items[i].getAttribute('aria-current') === 'page';
       };
       if (items.length !== 8 || !await visit(7, 'help') || !document.querySelector('.tray-info') ||
           !document.querySelector('.help-topics') || document.querySelector('.network') ||
           !await visit(0, 'overview') || !document.querySelector('.network') ||
           document.querySelector('.tray-info, .help-topics')) return;
       step = 'binding';
       const api = window.go?.main?.Desktop;
       if (Object.keys(api).sort().join() !== 'Control,Directory,Inspect' || typeof api.Inspect !== 'function' ||
           typeof api.Control !== 'function' || typeof api.Directory !== 'function') return;
       if (await api.Directory('', 0, 0, 0, 0, 0, 0) !== 'hidden' ||
           await api.Directory('unverified', 100, 100, 560, 300, 900, 660) !== 'unavailable') return;
       if (await api.Control('unsupported', '') !== 'refresh') return;
       const exact = (o, keys) => o && Object.keys(o).sort().join() === keys;
       for (let attempt = 0; attempt < 2; attempt++) {
         step = 'inspect';
         const report = await api.Inspect();
         step = 'shape';
         if (!exact(report, 'at,network,platform,service,tray,versions') || report.tray !== false ||
             !exact(report.platform, 'binary_arch,native_arch,ready,vpn_backend,windows_10_11_x64_target,windows_build,windows_server_x64_target,wintun_0_14_1_sha256,wintun_signature') ||
             !exact(report.service, 'location,startup,state') ||
             !exact(report.versions, 'base,core,desktop,kind') ||
             !exact(report.network, report.network?.peers === null ?
               'active,expired,offline,online,peers,state' : 'active,expired,offline,online,paths,peers,state')) return;
         step = 'timestamp';
         if (typeof report.at !== 'string' || !Number.isFinite(Date.parse(report.at))) return;
         step = 'platform';
         const p = report.platform;
         if (!Number.isSafeInteger(p.windows_build) || p.windows_build <= 0 ||
             !['amd64','arm64','unknown'].includes(p.native_arch) ||
             !['amd64','arm64'].includes(p.binary_arch) ||
             typeof p.windows_10_11_x64_target !== 'boolean' ||
             typeof p.windows_server_x64_target !== 'boolean' ||
             (p.windows_server_x64_target && (p.windows_10_11_x64_target || ![20348,26100].includes(p.windows_build) ||
               p.native_arch !== 'amd64' || p.binary_arch !== 'amd64')) ||
             p.ready !== false || p.vpn_backend !== 'not_linked' ||
             !['match','mismatch','missing','unreadable','unsupported_arch'].includes(p.wintun_0_14_1_sha256) ||
             !['verified_cached','revocation_unknown','untrusted','verification_error','not_checked'].includes(p.wintun_signature)) return;
         step = 'service';
         const s = report.service;
         if (!['unknown','running','stopped','paused','changing','missing'].includes(s.state) ||
             !['unknown','separate','adjacent'].includes(s.location) ||
             !['unknown','automatic','delayed','manual','disabled'].includes(s.startup)) return;
         step = 'versions';
         const v = report.versions;
         if (v.desktop !== '`+buildversion.Current+`' || v.base !== '1.106.6' ||
             !['unknown','observer-dev','unstamped','reported'].includes(v.kind) ||
             (v.kind === 'unknown' ? v.core !== '' : !/^1\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})$/.test(v.core)) ||
             (['observer-dev','unstamped'].includes(v.kind) && v.core !== v.base) ||
             (s.state !== 'running' && v.kind !== 'unknown')) return;
         step = 'network';
         const n = report.network;
         if (!['unknown','NeedsLogin','NeedsMachineAuth','Starting','Stopped','NoState','Running','expired'].includes(n.state) ||
             (s.state !== 'running' && n.state !== 'unknown')) return;
         const counts = [n.peers,n.active,n.expired,n.online,n.offline];
         if (!counts.every(v => v === null) && !(n.state === 'Running' &&
             counts.every(v => Number.isSafeInteger(v) && v >= 0) && n.active + n.expired <= n.peers &&
             n.online + n.offline + n.expired === n.peers)) return;
         step = 'paths';
         if (n.peers !== null) {
           if (!exact(n.paths, 'direct4,direct6,peerRelay,unknown')) return;
           const buckets = Object.values(n.paths);
           if (!buckets.every(v => Number.isSafeInteger(v) && v >= 0) ||
               buckets.reduce((sum, count) => sum + count, 0) !== n.active) return;
         }
       }
       step = 'complete';
     } finally { window.runtime.EventsEmit('lab-result', step) }
    })()`)
			})
		},
		OnShutdown: func(ctx context.Context) { app.stop(ctx); close(stopped) },
	}
	finished := make(chan error, 1)
	invokeUI <- func() { finished <- wails.Run(cfg) }
	err = <-finished
	if err != nil {
		t.Fatal("hidden desktop failed")
	}
	select {
	case step := <-result:
		if step != "complete" {
			t.Fatal("native bridge failed at", step)
		}
	default:
		t.Fatal("no native callback")
	}
}
