package wincollector

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

func TestBindingAndPublicStatusAreSeparate(t *testing.T) {
	b := Binding{IP: netip.MustParseAddr("100.64.0.7"), Pin: [32]byte{1}, Generation: [16]byte{2}}
	if !b.Valid() {
		t.Fatal("fixture")
	}
	data, err := json.Marshal(b)
	var actual Binding
	if err != nil || decodeRecord(data, &actual) != nil || actual != b {
		t.Fatal("binding not preserved")
	}
	for _, bad := range [][]byte{nil, append(data, ' '), append([]byte("{\"other\":1,"), data[1:]...), make([]byte, 1025)} {
		if decodeRecord(bad, &actual) == nil {
			t.Fatal("noncanonical binding accepted")
		}
	}
	for _, change := range []func(*Binding){
		func(v *Binding) { v.Pin = [32]byte{} }, func(v *Binding) { v.Generation = [16]byte{} }, func(v *Binding) { v.IP = netip.MustParseAddr("192.0.2.7") },
		func(v *Binding) { v.Domain = "not a domain" }, func(v *Binding) { v.Domain = "control.ts.net" },
	} {
		v := b
		change(&v)
		if v.Valid() {
			t.Fatal("invalid destination accepted")
		}
	}
	now := time.Unix(10000, 0)
	p := pulse{PID: 8, Health: Health{State: Sending, Updated: 9999, LastAck: 9998}}
	for _, c := range []struct {
		pid     uint32
		running bool
		dt      int
		want    string
	}{
		{8, true, 0, Sending}, {7, true, 0, Starting}, {8, false, 0, Stopped}, {8, true, 60, Stale}, {8, true, -2, Stale},
	} {
		v := observed(p, c.pid, c.running, true, now.Add(time.Duration(c.dt)*time.Second))
		if v.State != c.want || v.State != Sending && v.LastAck > 0 {
			t.Fatalf("stale beat %+v", v)
		}
		out, e := json.Marshal(v)
		if e != nil || strings.Contains(string(out), "PID") || strings.Contains(string(out), "pin") || strings.Contains(string(out), b.IP.String()) {
			t.Fatal("status leaks binding")
		}
	}
	p.Health.State = Rejected
	if observed(p, 8, false, true, now).State != Rejected {
		t.Fatal("reason cleared after stop")
	}
}

func TestCollectorNeverManagesThirdPartyServices(t *testing.T) {
	path := "C:\\Program Files\\Sample\\observer-agent-full.exe"
	cfg := mgr.Config{ServiceType: windows.SERVICE_WIN32_OWN_PROCESS, StartType: mgr.StartAutomatic,
		BinaryPathName: syscall.EscapeArg(path) + " full-service run", DisplayName: displayName, ServiceStartName: account, ErrorControl: mgr.ErrorNormal}
	if !matches(cfg, path) {
		t.Fatal("fixture")
	}
	for _, change := range []func(*mgr.Config){
		func(c *mgr.Config) { c.ServiceType = windows.SERVICE_WIN32_SHARE_PROCESS }, func(c *mgr.Config) { c.StartType = mgr.StartManual },
		func(c *mgr.Config) { c.BinaryPathName += " -x" }, func(c *mgr.Config) { c.ServiceStartName = "LocalSystem" }, func(c *mgr.Config) { c.LoadOrderGroup = "network" },
		func(c *mgr.Config) { c.Dependencies = []string{"Tailscale"} }, func(c *mgr.Config) { c.DisplayName = "Tailscale" },
		func(c *mgr.Config) { c.ErrorControl = mgr.ErrorCritical },
	} {
		c := cfg
		change(&c)
		if matches(c, path) {
			t.Fatal("foreign service accepted")
		}
	}
	if !slices.Equal(recoveries(), []mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: 10 * time.Second}, {Type: mgr.ServiceRestart, Delay: 30 * time.Second}, {Type: mgr.ServiceRestart, Delay: 120 * time.Second}, {Type: mgr.NoAction}}) {
		t.Fatal("unexpected recovery policy")
	}
}

func TestControlDispatcherDuringColdStart(t *testing.T) {
	for _, stop := range []svc.Cmd{svc.Stop, svc.Shutdown} {
		for _, slow := range []bool{true, false} {
			r := make(chan svc.ChangeRequest, 4)
			out := make(chan svc.Status, 8)
			ended := make(chan uint32, 1)
			release := make(chan struct{})
			started := make(chan struct{})
			exit := make(chan struct{})
			sup := Supervisor{Run: func(ctx context.Context, send func(string)) error {
				defer close(exit)
				send(Waiting)
				close(started)
				<-ctx.Done()
				if slow {
					<-release
				}
				return ctx.Err()
			}, Publish: func(h Health) error { return nil }}
			go func() { _, code := handle(sup, r, out, 100*time.Millisecond); ended <- code }()
			select {
			case <-started:
			case <-time.After(4 * time.Second):
				t.Fatal("no worker")
			}
			r <- svc.ChangeRequest{Cmd: svc.Interrogate}
			r <- svc.ChangeRequest{Cmd: stop}
			for _, st := range []svc.State{svc.Running, svc.Running, svc.StopPending} {
				select {
				case v := <-out:
					if v.State != st {
						t.Fatalf("unexpected %v", v)
					}
				case <-time.After(4 * time.Second):
					t.Fatal("SCM status timeout")
				}
			}
			select {
			case code := <-ended:
				if (code == 0) == slow {
					t.Errorf("incorrect shutdown completion %v", code)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("stop timeout")
			}
			close(release)
			select {
			case <-exit:
			case <-time.After(time.Second):
				t.Fatal("worker left alive")
			}
		}
	}
	if err := RunService(nil); !errors.Is(err, ErrSetup) {
		t.Fatal("interactive run")
	}
}
