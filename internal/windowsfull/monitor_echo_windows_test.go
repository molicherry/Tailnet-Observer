package windowsfull

import (
	"bytes"
	"net/netip"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
)

func TestMonitorEchoRequiresNegotiatedFocus(t *testing.T) {
	h := MonitorHello{'T', 'O', 'F', '1', 1}
	for _, bad := range []MonitorTarget{
		{EchoResults: true}, {EchoResults: true, IP: netip.MustParseAddr("100.64.0.1")},
		{EchoResults: true, Focus: "peer", Renew: true},
	} {
		if _, err := MonitorRequest(h, bad); err == nil {
			t.Fatal("output enabled on the wrong request")
		}
	}
	for _, output := range []bool{false, true} {
		target := MonitorTarget{Focus: "peer", EchoResults: output}
		frame, err := MonitorRequest(h, target)
		if err != nil || string(frame[:4]) != map[bool]string{false: "TOF3", true: "TOF4"}[output] {
			t.Fatal("wrong focus version")
		}
		for i := range frame {
			if _, _, err := ReadMonitorRequest(bytes.NewReader(frame[:i])); err == nil {
				t.Fatal("truncated focus accepted")
			}
		}
		if hello, got, err := ReadMonitorRequest(bytes.NewReader(frame)); err != nil || hello != h || got != target {
			t.Fatal("focus round trip")
		}
	}
}

func TestMonitorEchoFixedWire(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Millisecond)
	for _, test := range []EchoResult{
		{at, ingest.ProbeReceived, time.Nanosecond},
		{at, ingest.ProbeReceived, 3 * time.Second},
		{at, ingest.ProbeTimeout, 0},
		{at, ingest.ProbeCanceled, 0},
		{at, ingest.ProbeUnavailable, 0},
	} {
		frame, ok := test.Frame()
		if !ok || len(frame) != 14 || frame[0] != MonitorEcho {
			t.Fatal("unexpected format")
		}
		if got, valid := ReadEchoFrame(frame); !valid || got != test {
			t.Fatal("echo round trip")
		}
		for i := range frame {
			if _, ok := ReadEchoFrame(frame[:i]); ok {
				t.Fatal("partial frame accepted")
			}
		}
		for _, f := range [][]byte{append(bytes.Clone(frame), 1), append([]byte{MonitorApproved}, frame[1:]...), append([]byte{MonitorEcho, 0xff}, frame[2:]...),
			append(bytes.Clone(frame[:2]), make([]byte, 12)...), append(bytes.Clone(frame[:10]), 255, 255, 255, 255)} {
			if _, ok := ReadEchoFrame(f); ok {
				t.Fatal("malformed frame")
			}
		}
	}
	for _, bad := range []EchoResult{
		{}, {at, "raw error", 0}, {at, ingest.ProbeReceived, 0}, {at, ingest.ProbeReceived, 3*time.Second + 1},
		{at, ingest.ProbeTimeout, time.Millisecond}, {time.Time{}, ingest.ProbeCanceled, 0},
	} {
		if _, ok := bad.Frame(); ok {
			t.Fatal("invalid echo")
		}
	}
}
