//go:build desktop

package main

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"sync"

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
	trayCtx, cancel := context.WithCancel(context.Background())
	var once sync.Once
	trayDone := make(chan struct{})
	err = wails.Run(&options.App{
		Title: "Observer Desktop", Width: 1080, Height: 770, MinWidth: 730, MinHeight: 600,
		BackgroundColour: options.NewRGB(246, 248, 250),
		AssetServer:      &assetserver.Options{Assets: root},
		DragAndDrop:      &options.DragAndDrop{DisableWebViewDrop: true},
		Windows:          &windows.Options{Theme: windows.Light},
		OnStartup:        app.start,
		OnDomReady: func(ctx context.Context) {
			once.Do(func() {
				go func() {
					defer close(trayDone)
					desktopNotifications(ctx, trayCtx)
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

func desktopNotifications(app, ctx context.Context) {
	events := make(chan trayAction, 4)
	done := make(chan error, 1)
	go func() {
		done <- runTray(ctx, func(a trayAction) {
			select {
			case events <- a:
			case <-ctx.Done():
			}
		}, (*notifyData).add, func(n *notifyData) { n.apply(2) })
	}()
	hidden := false
	show := func() { runtime.WindowShow(app); runtime.WindowUnminimise(app); hidden = false }
	for {
		select {
		case <-done:
			// Leave the window usable if the notification area disappeared.
			if hidden && ctx.Err() == nil {
				show()
			}
			return
		case a := <-events:
			if ctx.Err() != nil {
				continue
			}
			switch a {
			case trayShow:
				show()
			case trayHide:
				runtime.WindowHide(app)
				hidden = true
			case trayExit:
				runtime.Quit(app)
			}
		}
	}
}
