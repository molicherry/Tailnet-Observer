//go:build desktop

package main

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	root, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		fmt.Fprintln(os.Stderr, "desktop assets unavailable")
		os.Exit(1)
	}
	app := newDesktop()
	app.startup = &monitorStartup{run: installedMonitor}
	app.setup = len(os.Args) == 2 && os.Args[1] == "--setup-monitor"
	startInTray := len(os.Args) == 2 && os.Args[1] == "--tray"
	var quitting atomic.Bool
	raise := make(chan struct{}, 1)
	trayCtx, cancel := context.WithCancel(context.Background())
	var once sync.Once
	trayDone := make(chan struct{})
	err = wails.Run(&options.App{
		StartHidden: startInTray,
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: "e1457ec8-20d3-48ab-8d31-ba85bad7037c",
			OnSecondInstanceLaunch: func(options.SecondInstanceData) {
				// A second instance may only bring the current one forward.
				// Never process command lines from another window.
				select {
				case raise <- struct{}{}:
				default:
				}
			},
		},
		OnBeforeClose: func(ctx context.Context) bool {
			if !app.attached.Load() || quitting.Load() {
				quitting.Store(true)
				return app.deferDirectoryClose(ctx, runtime.Quit)
			}
			app.hideDirectory()
			runtime.WindowHide(ctx)
			return true
		},
		Title: "Tailnet Observer", Width: 1080, Height: 770, MinWidth: 730, MinHeight: 600,
		BackgroundColour: options.NewRGB(246, 248, 250),
		AssetServer:      &assetserver.Options{Assets: root},
		DragAndDrop:      &options.DragAndDrop{DisableWebViewDrop: true},
		Windows:          &windows.Options{Theme: windows.Light},
		OnStartup:        app.start,
		OnDomReady: func(ctx context.Context) {
			once.Do(func() {
				go func() {
					defer close(trayDone)
					desktopNotifications(ctx, trayCtx, app, raise, &app.attached, &quitting)
				}()
			})
		},
		OnShutdown: func(ctx context.Context) { cancel(); app.stop(ctx) },
		Bind:       []interface{}{app},
	})
	cancel()
	once.Do(func() { close(trayDone) })
	<-trayDone
	if err != nil {
		fmt.Fprintln(os.Stderr, "desktop startup failed")
		os.Exit(1)
	}
}

func desktopNotifications(app, ctx context.Context, owner *Desktop, raise <-chan struct{}, attached, quitting *atomic.Bool) {
	events := make(chan trayAction, 4)
	done := make(chan error, 1)
	go func() {
		done <- runTray(ctx, func(a trayAction) {
			select {
			case events <- a:
			case <-ctx.Done():
			}
		}, func(n *notifyData) bool {
			ok := n.add()
			attached.Store(ok)
			return ok
		}, func(n *notifyData) { attached.Store(false); n.apply(2) }, owner)
	}()
	show := func() { runtime.WindowShow(app); runtime.WindowUnminimise(app) }
	cache, stop := context.WithCancel(ctx)
	defer stop()
	go owner.keepMenu(cache)
	for {
		select {
		case <-done:
			// Leave the window usable if the notification area disappeared.
			attached.Store(false)
			if ctx.Err() == nil && !quitting.Load() {
				show()
			}
			return
		case <-raise:
			if ctx.Err() == nil {
				show()
			}
		case a := <-events:
			if ctx.Err() != nil {
				continue
			}
			switch a {
			case trayShow:
				show()
				runtime.EventsEmit(app, "observer:tray", "overview")
			case trayHide:
				owner.hideDirectory()
				runtime.WindowHide(app)
			case trayExit:
				quitting.Store(true)
				runtime.Quit(app)
			default:
				if route := trayDestination(a); route != "" {
					show()
					runtime.EventsEmit(app, "observer:tray", route)
				}
			}
		}
	}
}

func (d *Desktop) keepMenu(ctx context.Context) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		view := d.tray.Load()
		session := d.sharing.Load()
		if (view == nil || time.Since(view.at) >= 30*time.Second || session != nil) && d.actions != nil {
			read, cancel := context.WithTimeout(ctx, 7*time.Second)
			s, _, err := d.actions.read(read)
			// The WebView does not poll while hidden. Fail closed only for
			// the session observed before this read, never a replacement.
			if session != nil && (err != nil || read.Err() != nil || !session.belongs(s)) {
				session.cancel()
			}
			if err == nil && read.Err() == nil {
				d.tray.CompareAndSwap(view, &trayView{time.Now(), s.state, s.view()})
			} else {
				d.tray.CompareAndSwap(view, nil)
			}
			cancel()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
