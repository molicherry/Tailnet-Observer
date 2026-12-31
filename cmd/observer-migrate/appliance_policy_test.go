package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBusyBoxAllowlistedModes(t *testing.T) {
	for _, tc := range []struct {
		v             string
		relogin, keep bool
	}{
		{"1.106.4", true, false}, {"1.106.4-t88274021a-g0d21e28df", true, false}, {"1.106.6", true, true},
		{"1.106.6-tbd219a18", true, true}, {"1.106.6-tabcdef99", false, false},
		{"1.106.5", false, false}, {"1.106.4-extra", false, false}, {"1.104.7", false, false}, {"1.108.0", false, false},
	} {
		if bbSupports(tc.v, false) != tc.relogin || bbSupports(tc.v, true) != tc.keep {
			t.Errorf("version %q", tc.v)
		}
	}
	for _, x := range []string{"", "./tailscale", "../../tailscale", "/tmp/tailscale", bbOperator, "tailscale\n"} {
		if bbStockTarget(x) {
			t.Errorf("allowed link %q", x)
		}
	}
	for _, x := range []string{"tailscale", "../init.d/tailscale", "/etc/init.d/tailscale"} {
		if !bbStockTarget(x) {
			t.Errorf("wrong link %q", x)
		}
	}
}

func TestBusyBoxBootPolicyAndInterruptedIntents(t *testing.T) {
	for _, phase := range []string{switching, waiting, verified, committing, committed, recovering, restored, rescue} {
		t.Run(phase, func(t *testing.T) {
			m := newLab()
			m.must(t, "begin", "verify", "confirm")
			m.disk.Phase = phase
			m.at.Boot = hash([]byte("other boot"))
			now := m.disk
			calls := 0
			done, e := bbDispatch(t.Context(), m, &now, now.ID, func() error { calls++; return errBBWriter })
			switch phase {
			case committed:
				if !errors.Is(e, errBBWriter) || calls != 1 || done || now.Phase != committed {
					t.Fatal("collector problem reverted a committed core")
				}
			case restored, rescue:
				if e != nil || calls > 0 || !done || now.Phase != phase {
					t.Fatal("acted on terminal recovery phase")
				}
			default:
				if !done || calls > 0 || now.Phase != restored || m.disk.Phase != restored {
					t.Fatalf("pending run booted Full in %s", phase)
				}
			}
			if _, err := bbDispatch(t.Context(), m, &now, "another", func() error { t.Fatal("foreign run"); return nil }); !errors.Is(err, errInvalid) {
				t.Fatal("run not pinned")
			}
		})
	}
}

func TestBusyBoxRetryBudgetAndHealth(t *testing.T) {
	var f bbFailures
	now := time.Unix(1000, 0)
	for i, d := range []time.Duration{0, 5, 15, 35} {
		at := now.Add(d * time.Second)
		if i > 0 {
			if restart, exhausted := f.absent(at.Add(-time.Millisecond)); restart || exhausted {
				t.Fatal("backoff shortened")
			}
		}
		start, done := f.absent(at)
		if start != (i < 3) || done != (i == 3) {
			t.Fatalf("budget %d", i)
		}
		f.healthy(at.Add(time.Second))
	}
	f.healthy(now.Add(97 * time.Second))
	if start, done := f.absent(now.Add(98 * time.Second)); !start || done || f.attempts != 1 {
		t.Fatal("did not replenish after healthy interval")
	}
}

func TestBusyBoxMonitorBindsNamespaceAndAccount(t *testing.T) {
	const p = "root:x:0:0:root:/:/bin/sh\nobserver-full:x:123:124:Full:/nonexistent:/bin/false\n"
	const g = "root:x:0:\nobserver-full:x:124:\n"
	u, e := bbAccountFor([]byte(p), []byte(g))
	if e != nil || u != (bbAccount{uid: 123, gid: 124}) {
		t.Fatal("dedicated account rejected")
	}
	for _, x := range [][2]string{
		{"", g}, {p, ""}, {p + p, g}, {p, g + g}, {p, g + "other:x:9:observer-full\n"},
		{p + "other:x:123:125::/:/bin/false\n", g}, {p + "other:x:125:124::/:/bin/false\n", g},
		{strings.Replace(p, ":123:", ":0:", 1), g}, {strings.Replace(p, ":123:", ":65534:", 1), g},
		{strings.Replace(p, "/bin/false", "/bin/sh", 1), g}, {p, g + "other:x:124:\n"}, {p, strings.TrimSpace(g) + "other\n"},
	} {
		if _, e = bbAccountFor([]byte(x[0]), []byte(x[1])); e == nil {
			t.Fatal("unsafe service account")
		}
	}
	ok := []string{"100.64.0.9", "receiver", "network"}
	if !bbJoinTarget(ok) || !bbJoinTarget(append(ok, "--https", "example.invalid")) {
		t.Fatal("valid private target rejected")
	}
	for _, x := range [][]string{nil, {"192.0.2.4", "srv", "tail"}, {"100.64.0.9", "srv", "tail/other"},
		{"::ffff:100.64.0.9", "srv", "tail"}, {"fd7a:115c:a1e0::1", "srv", "tail"},
		append(ok, "--key", "untrusted"), append(ok, "--https", "peer.ts.net"), append(ok, "--https", "example.invalid:443"), append(ok, "--https", "127.0.0.1"),
	} {
		if bbJoinTarget(x) {
			t.Fatal("untrusted or unbound target")
		}
	}
	b := bbBinding{Run: demoRun, Target: hash([]byte("target")), Collector: "fc-" + demoRun, UID: 123, GID: 124, Enabled: true}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if got, e := bbDecodeBinding(raw, demoRun); e != nil || got != b {
		t.Fatal("binding roundtrip")
	}
	if _, e := bbDecodeBinding(raw, strings.Repeat("b", 32)); e == nil {
		t.Fatal("cross-run credential reuse")
	}
	for _, bad := range [][]byte{append(bytes.Clone(raw), '\n'), bytes.Replace(raw, []byte("fc-"), []byte("lc-"), 1), bytes.Replace(raw, []byte("123"), []byte("0"), 1),
		append([]byte("{\"Enabled\":false,"), raw[1:]...)} {
		if _, e = bbDecodeBinding(bad, demoRun); e == nil {
			t.Fatal("accepted ambiguous or invalid writer")
		}
	}
}

func TestBusyBoxReceiptIsEvidenceNotLiveness(t *testing.T) {
	fc := "fc-" + demoRun
	for _, phase := range []string{"pending", "active"} {
		id, got, e := bbJoinResult([]byte("Collector " + fc + " " + phase + "\nother private detail\n"))
		if e != nil || id != fc || got != phase {
			t.Fatal("pairing receipt")
		}
	}
	for _, msg := range []string{"Collector bad pending\n", "Collector " + fc + " active extra", "Collector " + fc + " denied", "secret\nCollector " + fc + " pending"} {
		if _, _, e := bbJoinResult([]byte(msg)); e == nil {
			t.Fatal("unexpected output accepted")
		}
	}
	var r bbReceipt
	write := func(s string) {
		t.Helper()
		if n, e := r.Write([]byte(s)); n != len(s) || e != nil {
			t.Fatal("bad receipt read")
		}
	}
	write("Full started.\nObserver server 25j\n" + strings.Repeat("x", 256) + "Full snapshot acknowledged\n")
	write("Lite snapshot acknowledged\nFull snapshot acknowledged (old)\n")
	if bbReceiptState(&r) != "awaiting-receipt" || r.at.Load() != 0 {
		t.Fatal("liveness was mistaken for a receipt")
	}
	write("Waiting for approval of collector " + fc + "\n")
	write("Full snapshot ack")
	if bbReceiptState(&r) != "pending" || r.at.Load() != 0 {
		t.Fatal("partial receipt accepted")
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 1000 {
				if bbReceiptState(&r) == "" {
					t.Error("missing phase")
				}
			}
		})
	}
	write("nowledged\n")
	wg.Wait()
	if r.at.Load() == 0 || bbReceiptState(&r) != "acknowledged" || !bytes.Equal(r.line[:], make([]byte, len(r.line))) {
		t.Fatal("missing ack or retained raw output")
	}
	instance := strings.Repeat("f", 32)
	prefix := demoRun + " " + instance + " "
	now := time.Unix(104, 0)
	for _, tc := range []struct{ row, state, last string }{
		{prefix + "pending 0\n", "pending", "unconfirmed"},
		{prefix + "awaiting-receipt 0\n", "awaiting-receipt", "unconfirmed"},
		{prefix + "acknowledged 103\n", "acknowledged", "1970-01-01T00:01:43Z"},
		{prefix + "acknowledged 105\n", "running", "unconfirmed"},
		{prefix + "acknowledged 0\n", "running", "unconfirmed"},
		{prefix + "acknowledged 103", "running", "unconfirmed"},
		{prefix + "pending 100\n", "running", "unconfirmed"},
		{prefix + "other 100\n", "running", "unconfirmed"},
		{demoRun + " " + demoRun + " acknowledged 103\n", "running", "unconfirmed"},
		{instance + " " + instance + " acknowledged 103\n", "running", "unconfirmed"},
	} {
		state, last := bbReceiptReport([]byte(tc.row), demoRun, instance, now)
		if state != tc.state || last != tc.last {
			t.Fatalf("receipt state %q, time %q, want %q / %q", state, last, tc.state, tc.last)
		}
	}
}
