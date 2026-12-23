package windowsfull

import (
	"bytes"
	"net/netip"
	"testing"
)

func TestMonitorStartupFrames(t *testing.T) {
	hello := MonitorHello{'T', 'O', 'F', '1', 3}
	for _, mode := range []byte{StartupQuery, StartupEnable, StartupDisable, StartupResume} {
		opt := MonitorStartup{Mode: mode, Account: [32]byte{4}}
		if mode != StartupQuery {
			opt.Grant = [32]byte{7}
		}
		target := MonitorTarget{Startup: opt}
		b, err := MonitorRequest(hello, target)
		if err != nil || len(b) != len(hello)+65 || string(b[:4]) != "TOF5" {
			t.Fatal("frame shape", mode)
		}
		h, got, err := ReadMonitorRequest(bytes.NewReader(b))
		if err != nil || h != hello || got != target {
			t.Fatal("changed startup request")
		}
		for j := range b {
			if _, _, e := ReadMonitorRequest(bytes.NewReader(b[:j])); e == nil {
				t.Fatal("partial frame", j)
			}
		}
		for _, pos := range []int{len(hello), len(hello) + 1, len(hello) + 33} {
			bad := bytes.Clone(b)
			if pos == len(hello) {
				bad[pos] = 99
			} else if pos == len(hello)+33 && mode == StartupQuery {
				bad[pos] = 1
			} else {
				bad[pos] = 0
			}
			if _, _, e := ReadMonitorRequest(bytes.NewReader(bad)); e == nil {
				t.Fatal("bad startup fields", mode, pos)
			}
		}
		for _, bad := range []MonitorTarget{
			{Startup: opt, IP: netip.MustParseAddr("100.64.0.9")}, {Startup: opt, Domain: "demo.example"},
			{Startup: opt, Renew: true}, {Startup: opt, Focus: "peer"}, {Startup: opt, EchoResults: true},
		} {
			if _, e := MonitorRequest(hello, bad); e == nil {
				t.Fatal("startup combined with another operation")
			}
		}
	}
}
