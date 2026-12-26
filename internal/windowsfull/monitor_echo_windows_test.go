package windowsfull

import (
	"bytes"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
)

func TestMonitorReceiptNegotiationKeepsAllRequestsBound(t *testing.T) {
	h := MonitorHello{'T', 'O', 'F', '1', 1}
	for i, target := range []MonitorTarget{
		{}, {IP: netip.MustParseAddr("100.64.0.1")}, {Focus: "test"}, {Focus: "test", EchoResults: true},
		{Startup: MonitorStartup{Mode: StartupEnable, Account: [32]byte{1}, Grant: [32]byte{1}}},
		{Focus: "first", SecondFocus: "second", EchoResults: true},
	} {
		old, err := MonitorRequest(h, target)
		newer, vErr := VersionedMonitorRequest(h, target)
		if err != nil || vErr != nil || newer[3] != byte('1'+i) || string(newer[:3]) != "TOV" || !bytes.Equal(old[3:], newer[3:]) {
			t.Fatalf("unbound request %d", i)
		}
		for _, frame := range [][]byte{old, newer} {
			for n := range frame {
				if _, _, versions, err := ReadMonitorSession(bytes.NewReader(frame[:n])); err == nil || versions {
					t.Fatal("accepted a truncated monitor request")
				}
			}
			got, dst, versions, err := ReadMonitorSession(bytes.NewReader(frame))
			if err != nil || got != h || dst != target || versions != (frame[2] == 'V') {
				t.Fatalf("wrong session for %d", i)
			}
		}
	}
	if !bytes.Equal(ReceiptFrame(""), []byte{MonitorAcknowledged}) || !bytes.Equal(ReceiptFrame("host.invalid"), []byte{MonitorUnavailable}) {
		t.Fatal("legacy or invalid version misclassified")
	}
	frame := [ReceiptSize]byte(ReceiptFrame("v2.1.3-beta.6"))
	if version, ok := ReceiptVersion(frame); !ok || version != "v2.1.3-beta.6" {
		t.Fatal("receipt frame did not round trip")
	}
	frame[ReceiptSize-1] = 1
	if _, ok := ReceiptVersion(frame); ok {
		t.Fatal("accepted non-zero padding")
	}
}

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

func TestMonitorEchoPairIsExplicitAndBound(t *testing.T) {
	h := MonitorHello{'T', 'O', 'F', '1', 1}
	pair := MonitorTarget{Focus: "first", SecondFocus: "second", EchoResults: true}
	frame, err := MonitorRequest(h, pair)
	if err != nil || string(frame[:4]) != "TOF6" {
		t.Fatal("pair request")
	}
	for i := range frame {
		if _, got, err := ReadMonitorRequest(bytes.NewReader(frame[:i])); err == nil || got != (MonitorTarget{}) {
			t.Fatalf("truncation %d accepted", i)
		}
	}
	if got, targets, err := ReadMonitorRequest(bytes.NewReader(frame)); err != nil || got != h || targets != pair {
		t.Fatal("target order changed")
	}
	for _, bad := range []MonitorTarget{
		{SecondFocus: "second", EchoResults: true}, {Focus: "first", SecondFocus: "second"},
		{Focus: "first", SecondFocus: "first", EchoResults: true}, {Focus: "first", SecondFocus: strings.Repeat("a", 129), EchoResults: true},
		{Focus: "first", SecondFocus: "bad\nname", EchoResults: true}, {Focus: "first", SecondFocus: "second", EchoResults: true, Renew: true},
		{Focus: "first", SecondFocus: "second", EchoResults: true, IP: netip.MustParseAddr("100.64.0.1")},
		{Focus: "first", SecondFocus: "second", EchoResults: true, Startup: MonitorStartup{Mode: StartupEnable, Account: [32]byte{1}, Grant: [32]byte{1}}},
	} {
		if _, err := MonitorRequest(h, bad); err == nil {
			t.Fatal("bad pair encoded")
		}
	}
	for _, tail := range [][]byte{{0}, {129}, {5, 'f', 'i', 'r', 's', 't'}, {1, '/'}} {
		b := append(bytes.Clone(frame[:len(h)+6]), tail...)
		if _, got, err := ReadMonitorRequest(bytes.NewReader(b)); err == nil || got != (MonitorTarget{}) {
			t.Fatal("bad pair decoded")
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
