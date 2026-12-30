package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	cu "github.com/molicherry/Tailnet-Observer/internal/clientupdate"
)

func testController(t *testing.T) *updateController {
	t.Helper()
	ch := "preview"
	if strings.HasPrefix(buildversion.Current, "v") {
		ch = "stable"
		if strings.Contains(buildversion.Current, "-beta.") {
			ch = "beta"
		}
	}
	c, err := cu.New(cu.Trust{Root: "https://releases.example.invalid/", Channel: ch, FeedKey: strings.Repeat("12", 32), SetupKey: strings.Repeat("34", 32)}, buildversion.Current)
	if err != nil {
		t.Fatal(err)
	}
	return &updateController{client: c, status: UpdatePanel{Phase: "idle", Channel: ch}, save: func(updateSettings) error { return nil }}
}

func TestUpdateScopeAndNativeChoice(t *testing.T) {
	r := testController(t)
	now := time.Now()
	if r.begin(t.Context(), "scheduled", "", now) {
		t.Fatal("implicit check")
	}
	stale := r.view(now)
	v := r.view(now)
	if r.begin(t.Context(), "update-check", stale.Revision, now) {
		t.Fatal("replayed")
	}
	for _, a := range []string{"update-open", "update-download", "update-off", "scheduled", "update-check https://untrusted.example.invalid/"} {
		if r.prompt(a, v.Revision) != "" {
			t.Fatal("forbidden action")
		}
	}
	if r.prompt("update-on", v.Revision) == "" {
		t.Fatal("no confirmation")
	}
	if r.begin(t.Context(), "update-on", v.Revision, now.Add(observationLifetime+time.Second)) {
		t.Fatal("expired selection")
	}
	if !r.begin(t.Context(), "update-on", v.Revision, now) {
		t.Fatal("opt-in failed")
	}
	if r.begin(t.Context(), "update-on", v.Revision, now) {
		t.Fatal("double toggle")
	}
	select {
	case <-r.finished:
	case <-time.After(time.Second):
		t.Fatal("hung")
	}
	v = r.view(now)
	if !v.Automatic || v.Phase != "idle" {
		t.Fatal("unexpected launch")
	}
	if !r.begin(t.Context(), "update-off", v.Revision, now) {
		t.Fatal("disable")
	}
	<-r.finished
	if r.view(now).Automatic {
		t.Fatal("opt out")
	}
	if !dueUpdate(now, now.Unix()-86400) || dueUpdate(now, now.Unix()-86399) || dueUpdate(now, now.Unix()+10) {
		t.Fatal("periodic schedule")
	}
}

func TestUpdateNoImplicitNetworkOrCredentialStorage(t *testing.T) {
	var r updateController
	if r.begin(t.Context(), "update-check", "", time.Now()) || r.view(time.Now()).Revision != "" {
		t.Fatal("disabled channel")
	}
	r2 := testController(t)
	r2.save = func(updateSettings) error { return errors.New("do not display") }
	v := r2.view(time.Now())
	if !r2.begin(t.Context(), "update-check", v.Revision, time.Now()) {
		t.Fatal("manual check")
	}
	<-r2.finished
	if r2.view(time.Now()).Phase != "local-error" {
		t.Fatal("failure to store must stop request")
	}
	data, e := json.Marshal(r2.view(time.Now()))
	if e != nil || strings.Contains(string(data), "example.invalid") || strings.Contains(string(data), "do not display") {
		t.Fatal("untrusted update data escaped")
	}
	for _, b := range []string{"{}", `{"Automatic":true,"extra":1}`, strings.Repeat("x", 1025)} {
		s := updateSettings{}
		if readUpdateSettings([]byte(b), &s) == nil || s.Automatic {
			t.Fatal("unrecognized setting")
		}
	}
}

func TestUpdateShutdownWaitsForOutstandingTask(t *testing.T) {
	r := testController(t)
	resume := make(chan struct{})
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	r.save = func(updateSettings) error { <-resume; return cu.ErrLocal }
	v := r.view(time.Now())
	if !r.begin(ctx, "update-check", v.Revision, time.Now()) {
		t.Fatal("start")
	}
	var g sync.WaitGroup
	for i := 0; i < 25; i++ {
		g.Go(func() {
			x := r.view(time.Now())
			if x.Phase != "checking" || r.begin(ctx, "update-on", x.Revision, time.Now()) {
				t.Error("competing action")
			}
		})
	}
	g.Wait()
	done := r.stopping()
	if done == nil {
		t.Fatal("completion not tracked")
	}
	close(resume)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shutdown not bounded")
	}
}
