//go:build desktop

package main

import (
	"context"
	"embed"
	"errors"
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
	win "golang.org/x/sys/windows"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	if err := runDesktop(); err != nil {
		fmt.Fprintln(os.Stderr, "desktop startup or shutdown failed")
		os.Exit(1)
	}
}

func runDesktop() (result error) {
	instance, err := claimDesktop(desktopInstanceID)
	if err != nil || instance == 0 {
		return err
	}
	defer func() { result = errors.Join(result, win.CloseHandle(instance)) }()
	root, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		return err
	}
	app := newDesktop()
	app.startup = &monitorStartup{run: installedMonitor}
	app.setup = len(os.Args) == 2 && os.Args[1] == "--setup-monitor"
	startInTray := len(os.Args) == 2 && os.Args[1] == "--tray"
	var quitting atomic.Bool
	raise := make(chan struct{}, 1)
	trayCtx, cancel := context.WithCancel(context.Background())
	wakeDone := make(chan error, 1)
	go func() { wakeDone <- receiveShows(trayCtx, instance, raise) }()
	var once sync.Once
	trayDone := make(chan struct{})
	err = wails.Run(&options.App{
		StartHidden: startInTray,
		// Keep the legacy listener for older installed shortcuts. Current
		// second launches exit in claimDesktop without starting Wails.
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: desktopInstanceID,
			OnSecondInstanceLaunch: func(options.SecondInstanceData) {
				requestShow(raise)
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
	return errors.Join(err, <-wakeDone)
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
			// A notification failure must not disable second-instance wakeup.
			attached.Store(false)
			if ctx.Err() == nil && !quitting.Load() {
				withoutTray(ctx, raise, show)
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
				if quitting.CompareAndSwap(false, true) {
					runtime.Quit(app)
				}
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
	var last *trayView
	for ctx.Err() == nil {
		view := d.tray.Load()
		// A read ends slightly after a tick. Don't skip the next tick just
		// because our own previous read is a few milliseconds younger.
		if (view == nil || view == last || time.Since(view.at) >= 30*time.Second || d.sharing.Load() != nil) && d.actions != nil {
			read, cancel := context.WithTimeout(ctx, 7*time.Second)
			last = d.refreshTray(read, view)
			cancel()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
