package main

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"
)

func TestDirectoryRectangle(t *testing.T) {
	for _, test := range []struct {
		rect          directoryRect
		width, height int32
		want          bounds
	}{
		{directoryRect{245, 200, 800, 524, 1080, 768}, 1350, 960, bounds{306, 250, 1306, 905}},
		{directoryRect{70, 90, 640, 390, 768, 512}, 1536, 1024, bounds{140, 180, 1420, 960}},
		{directoryRect{0, 60, 340, 200, 340, 260}, 340, 260, bounds{0, 60, 340, 260}},
	} {
		if b, ok := test.rect.pixels(test.width, test.height); !ok || b != test.want {
			t.Errorf("placement %v: got %v %v", test.rect, b, ok)
		}
	}
	for _, bad := range []directoryRect{
		{}, {0, 70, 760, 450, 1000, 700}, {65, 70, 760, 450, 1000, 700}, {80, 47, 760, 450, 1000, 700},
		{80, 70, 760, 450, 839, 700}, {80, 70, 760, 450, 1000, 519}, {80, 70, 289, 450, 1000, 700},
		{80, 70, 760, 183, 1000, 700}, {80, 70, 760, 450, math.MaxInt, 700}, {math.MaxInt, 70, 760, 450, 1000, 700},
		{80, math.MaxInt, 760, 450, 1000, 700}, {80, 70, math.MaxInt, 450, 1000, 700}, {80, 70, 760, math.MaxInt, 1000, 700},
		{math.MinInt, 70, 760, 450, 1000, 700},
	} {
		if _, ok := bad.pixels(1000, 700); ok {
			t.Errorf("unbounded region accepted %v", bad)
		}
	}
}
func directoryFixture(t *testing.T) (*Desktop, *devicePanel, directoryRect) {
	t.Helper()
	d := &Desktop{}
	d.start(t.Context())
	t.Cleanup(func() { d.stop(t.Context()) })
	s := controlState{profile: "profile", user: "user", owner: 9, node: "node", state: "Running", prefs: preferenceState{want: true}, devices: []deviceLine{{id: "node", name: "studio", state: "本机"}}}
	d.last = &observation{at: time.Now(), revision: "verified", state: s}
	r := directoryRect{240, 210, 800, 500, 1100, 740}
	ctx, cancel := context.WithCancel(d.ctx)
	p := &devicePanel{ctx: ctx, cancel: cancel, owner: s, done: make(chan struct{})}
	p.view.Store(&directoryFrame{r, s.devices, d.last.at.Add(observationLifetime)})
	d.panel = p
	return d, p, r
}
func TestDirectoryObservationLifetime(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*observation)
	}{
		{"missing revision", func(o *observation) { o.revision = "" }},
		{"future", func(o *observation) { o.at = time.Now().Add(time.Minute) }},
		{"expired", func(o *observation) { o.at = time.Now().Add(-observationLifetime) }},
		{"missing devices", func(o *observation) { o.state.devices = nil }},
		{"other self", func(o *observation) { o.state.devices = []deviceLine{{id: "different"}} }},
		{"stopped", func(o *observation) { o.state.state = "Stopped" }},
		{"paused", func(o *observation) { o.state.prefs.want = false }},
		{"logged out", func(o *observation) { o.state.prefs.loggedOut = true }},
		{"user", func(o *observation) { o.state.user = "other" }},
		{"account", func(o *observation) { o.state.owner++ }},
		{"profile", func(o *observation) { o.state.profile = "another" }},
		{"node", func(o *observation) { o.state.node = "other"; o.state.devices = []deviceLine{{id: "other"}} }},
		{"unbound", func(o *observation) { o.state.profile = "" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			d, p, _ := directoryFixture(t)
			test.change(d.last)
			d.refreshDirectory()
			if p.ctx.Err() == nil || p.view.Load() != nil {
				t.Fatal("stale view survived")
			}
			p.replace(&directoryFrame{rows: []deviceLine{{id: "new"}}})
			if p.view.Load() != nil {
				t.Fatal("cancelled view revived")
			}
		})
	}
}

func TestDirectoryNavigationDoesNotConsumeActions(t *testing.T) {
	d, p, r := directoryFixture(t)
	reject := func(context.Context) uintptr { t.Fatal("unnecessary window lookup"); return 0 }
	d.busy = true
	if d.positionDirectory("verified", r, reject) != "busy" {
		t.Fatal("overlapped active operation")
	}
	d.busy = false
	r.left--
	if d.positionDirectory("verified", r, reject) != "busy" || p.view.Load().rect != r {
		t.Fatal("did not reuse starting child")
	}
	d.last.revision = "next"
	d.last.state.devices = []deviceLine{{id: "node", name: "new", state: "本机"}}
	d.refreshDirectory()
	if v := p.view.Load(); v == nil || v.rows[0].name != "new" || v.rect != r || d.last.revision != "next" {
		t.Fatal("refresh lost view")
	}
	if d.positionDirectory("verified", r, reject) != "unavailable" || p.ctx.Err() == nil || p.view.Load() != nil || d.last.revision != "next" {
		t.Fatal("old revision remained valid")
	}
	p.finish()
	if d.positionDirectory("next", r, func(context.Context) uintptr { return 0 }) != "inactive" || d.panel.view.Load() != nil {
		t.Fatal("no parent accepted")
	}
	if d.Directory("next", 0, 0, 0, 0, 0, 0) != "bounds" || d.Directory("", 0, 0, 0, 0, 0, 0) != "hidden" || d.last.revision != "next" {
		t.Fatal("invalid layout consumed observation")
	}
}

func TestDirectoryCloseWhileVisible(t *testing.T) {
	t.Run("rapid reopen keeps the old owner until its last message", func(t *testing.T) {
		d, p, rect := directoryFixture(t)
		d.hideDirectory()
		if status := d.positionDirectory("verified", rect, func(context.Context) uintptr {
			t.Fatal("started another child before the old one closed")
			return 0
		}); status != "busy" || d.panel != p {
			t.Fatal("lost the closing window", status)
		}
		p.finish()
	})
	d, p, rect := directoryFixture(t)
	resumed := make(chan bool, 2)
	retry := func(ctx context.Context) {
		resumed <- d.deferDirectoryClose(ctx, func(context.Context) { resumed <- true })
	}
	if !d.deferDirectoryClose(t.Context(), retry) || p.ctx.Err() == nil || p.view.Load() != nil {
		t.Fatal("did not cancel the visible child before parent closure")
	}
	if !d.deferDirectoryClose(t.Context(), retry) {
		t.Fatal("second close overtook the first")
	}
	if got := d.positionDirectory("verified", rect, func(context.Context) uintptr {
		t.Fatal("created another window during shutdown")
		return 0
	}); got != "hidden" {
		t.Fatal("admitted a stale resize while quitting")
	}
	select {
	case <-resumed:
		t.Fatal("quit retried before child exit")
	default:
	}
	p.finish()
	select {
	case again := <-resumed:
		if again {
			t.Fatal("quit deferred after child exit")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("quit never resumed")
	}
	empty := new(Desktop)
	if empty.deferDirectoryClose(t.Context(), retry) {
		t.Fatal("exit with no active directory must be immediate")
	}
}

func TestDirectoryConcurrentRefreshAndHide(t *testing.T) {
	d, p, r := directoryFixture(t)
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Go(func() {
			for j := 0; j < 100; j++ {
				d.refreshDirectory()
				p.replace(&directoryFrame{r, d.last.state.devices, time.Now().Add(time.Minute)})
			}
		})
	}
	wg.Go(func() { p.finish() })
	wg.Go(func() { d.hideDirectory() })
	wg.Wait()
	if p.ctx.Err() == nil || p.view.Load() != nil {
		t.Fatal("retired data retained")
	}
}
