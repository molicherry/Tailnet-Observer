//go:build windows && observer_windows_full

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestDesktopEchoStatusHasPriority(t *testing.T) {
	s := make(chan lite.EchoSample, 4)
	q := make(chan []byte, 1)
	s <- lite.EchoSample{At: time.Now(), Outcome: "raw rejection"}
	s <- lite.EchoSample{At: time.Now(), Outcome: ingest.ProbeReceived}
	s <- lite.EchoSample{At: time.Now(), Outcome: ingest.ProbeReceived, RTT: 2 * time.Millisecond, Second: true}
	s <- lite.EchoSample{At: time.Now(), Outcome: ingest.ProbeReceived, RTT: time.Millisecond}
	frames := monitorOutput{queue: q, samples: s}
	q <- monitorFrame("active")
	if f, ok := frames.next(); !ok || !bytes.Equal(f, []byte{windowsfull.MonitorApproved}) {
		t.Fatal("preview overtook authorization")
	}
	f, ok := frames.next()
	got, valid := windowsfull.ReadEchoFrame(f)
	if !ok || !valid || got.RTT != time.Millisecond {
		t.Fatal("unsafe numeric output")
	}
	s <- lite.EchoSample{At: time.Now(), Outcome: ingest.ProbeTimeout}
	close(q)
	if _, ok := frames.next(); ok {
		t.Fatal("preview after shutdown")
	}
}

// Model a preview selected at the same time as an already-sent status.
// The pending preview must not be lost, reordered with the next peer, or
// emitted if the status stream closes before it can be written.
func TestDesktopEchoSelectedDuringApproval(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Millisecond)
	first, valid := (windowsfull.EchoResult{At: at, Outcome: ingest.ProbeTimeout}).Frame()
	if !valid {
		t.Fatal("invalid test sample")
	}
	for _, closing := range []bool{false, true} {
		status := make(chan []byte, 2)
		samples := make(chan lite.EchoSample, 1)
		frames := monitorOutput{queue: status, samples: samples, paired: true, preview: first}
		status <- monitorFrame("pending")
		status <- monitorFrame("active")
		samples <- lite.EchoSample{At: at, Outcome: ingest.ProbeReceived, RTT: time.Millisecond, Second: true}
		if closing {
			close(status)
		}
		for _, state := range []string{"pending", "active"} {
			if got, ok := frames.next(); !ok || !bytes.Equal(got, monitorFrame(state)) {
				t.Fatal("status lost priority over the selected preview")
			}
		}
		if closing {
			if _, ok := frames.next(); ok {
				t.Fatal("selected preview escaped shutdown")
			}
			continue
		}
		if got, ok := frames.next(); !ok || !bytes.Equal(got, first) || frames.preview != nil || len(samples) != 1 {
			t.Fatal("selected sample was dropped or the next peer was consumed early")
		}
		second, ok := frames.next()
		if !ok || len(second) != windowsfull.EchoFrameSize || second[0] != windowsfull.MonitorSecondEcho || len(samples) != 0 {
			t.Fatal("lost the other peer")
		}
		close(status)
		if _, ok := frames.next(); ok {
			t.Fatal("duplicate preview")
		}
	}
}

func TestDesktopPairedEchoExclusions(t *testing.T) {
	var c liteCredential
	c.Namespace.LocalNodeID, c.Namespace.ServerNodeID = "local", "receiver"
	c.AgentID = "fc-" + strings.Repeat("a", 32)
	samples := make(chan lite.EchoSample, 1)
	for _, selection := range [][2]string{{"local", "peer"}, {"receiver", "peer"}, {"peer", "local"}, {"peer", "receiver"}, {"local", "receiver"}} {
		calls := 0
		got := desktopFocus(selection[0], selection[1], c, func(s string) {
			if s != "probe-excluded" {
				t.Fatal("unexpected status")
			}
			calls++
		}, samples)
		if calls != 1 || got.peer != "" || got.second != "" || got.samples != nil || !got.valid(c, false, "", true) {
			t.Fatal("unsafe partial fallback")
		}
	}
	got := desktopFocus("peer", "another", c, func(string) { t.Fatal("unexpected rejection") }, samples)
	if !got.valid(c, false, "", true) || got.valid(c, false, "", false) || got.valid(c, true, "", true) || got.valid(c, false, "public.invalid", true) {
		t.Fatal("invalid desktop scope")
	}
	for _, second := range []string{"local", "receiver", "peer", "invalid/"} {
		bad := got
		bad.second = second
		if bad.valid(c, false, "", true) {
			t.Fatal("unsafe scope accepted")
		}
	}
	cfg := echoDiagnostics(t.TempDir(), nil, c, "", got)
	if !cfg.FullEcho || !cfg.PairedEcho || len(cfg.Focus) != 2 || cfg.Focus[0] != "peer" || cfg.Focus[1] != "another" || cfg.EchoSamples != samples {
		t.Fatal("lost binding")
	}
	for _, id := range []string{"", "receiver", "other"} {
		if _, _, err := cfg.Ping(t.Context(), id); !errors.Is(err, errIdentity) {
			t.Fatal("unselected target got through")
		}
	}
}

func TestDesktopEchoNegotiation(t *testing.T) {
	for _, mode := range []string{"legacy", "single", "pair"} {
		preview := mode != "legacy"
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		r, w := io.Pipe()
		read, out := io.Pipe()
		stop := func() {
			cancel()
			if err := w.Close(); err != nil {
				t.Error(err)
			}
			if err := read.Close(); err != nil {
				t.Error(err)
			}
		}
		t.Cleanup(stop)
		done := make(chan error, 1)
		h := windowsfull.MonitorHello{'T', 'O', 'F', '1', 1}
		target := windowsfull.MonitorTarget{Focus: "private-target", EchoResults: preview}
		if mode == "pair" {
			target.SecondFocus = "private-second"
		}
		at := time.Now().UTC().Truncate(time.Millisecond)
		go func() {
			err := monitorSession(ctx, r, out, nil, func(live context.Context, hello windowsfull.MonitorHello, input windowsfull.MonitorTarget, notify func(string), samples chan<- lite.EchoSample) error {
				if h != hello || target != input || (samples != nil) != preview {
					return errors.New("wrong negotiation")
				}
				notify("active")
				if preview {
					samples <- lite.EchoSample{At: at, Outcome: ingest.ProbeTimeout}
					if mode == "pair" {
						samples <- lite.EchoSample{At: at, Outcome: ingest.ProbeReceived, RTT: time.Millisecond, Second: true}
					}
				}
				<-live.Done()
				return live.Err()
			})
			done <- errors.Join(err, out.Close())
		}()
		request, err := windowsfull.MonitorRequest(h, target)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(request); err != nil {
			t.Fatal(err)
		}
		length := 1
		if preview {
			length += windowsfull.EchoFrameSize
		}
		if mode == "pair" {
			length += windowsfull.EchoFrameSize
		}
		buf := make([]byte, length)
		if n, err := io.ReadFull(read, buf); err != nil || buf[0] != windowsfull.MonitorApproved {
			t.Fatalf("missing authorization mode=%s complete=%t bytes=%d previewFirst=%t", mode, err == nil, n, buf[0] == windowsfull.MonitorEcho || buf[0] == windowsfull.MonitorSecondEcho)
		}
		if preview {
			if got, ok := windowsfull.ReadEchoFrame(buf[1 : 1+windowsfull.EchoFrameSize]); !ok || got.At != at || got.Outcome != ingest.ProbeTimeout || got.RTT != 0 {
				t.Fatal("bad result")
			}
			if mode == "pair" {
				second := buf[1+windowsfull.EchoFrameSize:]
				if second[0] != windowsfull.MonitorSecondEcho {
					t.Fatal("missing secondary flag")
				}
				if _, ok := windowsfull.ReadEchoFrame(second); ok {
					t.Fatal("legacy child could accept paired data")
				}
				second[0] = windowsfull.MonitorEcho
				if r, ok := windowsfull.ReadEchoFrame(second); !ok || r.At != at || r.Outcome != ingest.ProbeReceived || r.RTT != time.Millisecond {
					t.Fatal("wrong secondary result")
				}
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		select {
		case e := <-done:
			if e != nil {
				t.Fatal(e)
			}
		case <-ctx.Done():
			t.Fatal("writer did not stop")
		}
		cancel()
	}
}
