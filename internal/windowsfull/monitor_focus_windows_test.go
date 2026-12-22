package windowsfull

import (
	"bytes"
	"net/netip"
	"strings"
	"testing"
)

func TestFocusResumeCannotEnrollOrSupplyRemoteCommands(t *testing.T) {
	h := MonitorHello{'T', 'O', 'F', '1', 1}
	for _, bad := range []MonitorTarget{
		{Focus: "test-node", Renew: true}, {Focus: "test-node", IP: netip.MustParseAddr("100.64.0.4")},
		{Focus: "other", Domain: "demo.example"}, {Focus: "/bin/echo"}, {Focus: strings.Repeat("x", 129)},
	} {
		if _, err := MonitorRequest(h, bad); err == nil {
			t.Fatal("invalid focus accepted")
		}
	}
	target := MonitorTarget{Focus: "test-node"}
	frame, err := MonitorRequest(h, target)
	if err != nil {
		t.Fatal(err)
	}
	for i := range frame {
		if _, _, err := ReadMonitorRequest(bytes.NewReader(frame[:i])); err == nil {
			t.Fatal("truncated request")
		}
	}
	if hello, got, err := ReadMonitorRequest(bytes.NewReader(frame)); err != nil || hello != h || got != target {
		t.Fatal("focus lost")
	}
	frame[len(frame)-1] = '\n'
	if _, _, err := ReadMonitorRequest(bytes.NewReader(frame)); err == nil {
		t.Fatal("bad ID")
	}
}
