//go:build windows && observer_windows_full

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestDesktopEchoStatusHasPriority(t *testing.T) {
	s := make(chan lite.EchoSample, 3)
	q := make(chan []byte, 1)
	s <- lite.EchoSample{At: time.Now(), Outcome: "raw rejection"}
	s <- lite.EchoSample{At: time.Now(), Outcome: ingest.ProbeReceived}
	s <- lite.EchoSample{At: time.Now(), Outcome: ingest.ProbeReceived, RTT: time.Millisecond}
	q <- monitorFrame("active")
	if f, ok := nextMonitorOutput(q, s); !ok || !bytes.Equal(f, []byte{windowsfull.MonitorApproved}) {
		t.Fatal("preview overtook authorization")
	}
	f, ok := nextMonitorOutput(q, s)
	got, valid := windowsfull.ReadEchoFrame(f)
	if !ok || !valid || got.RTT != time.Millisecond {
		t.Fatal("unsafe numeric output")
	}
	s <- lite.EchoSample{At: time.Now(), Outcome: ingest.ProbeTimeout}
	close(q)
	if _, ok := nextMonitorOutput(q, s); ok {
		t.Fatal("preview after shutdown")
	}
}

func TestDesktopEchoNegotiation(t *testing.T) {
	for _, preview := range []bool{false, true} {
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
		at := time.Now().UTC().Truncate(time.Millisecond)
		go func() {
			err := monitorSession(ctx, r, out, func(live context.Context, hello windowsfull.MonitorHello, input windowsfull.MonitorTarget, notify func(string), samples chan<- lite.EchoSample) error {
				if h != hello || target != input || (samples != nil) != preview {
					return errors.New("wrong negotiation")
				}
				notify("active")
				if preview {
					samples <- lite.EchoSample{At: at, Outcome: ingest.ProbeTimeout}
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
		buf := make([]byte, length)
		if _, err := io.ReadFull(read, buf); err != nil || buf[0] != windowsfull.MonitorApproved {
			t.Fatal("missing authorization")
		}
		if preview {
			if got, ok := windowsfull.ReadEchoFrame(buf[1:]); !ok || got.At != at || got.Outcome != ingest.ProbeTimeout || got.RTT != 0 {
				t.Fatal("bad result")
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
