package wincollector

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

type Factory func(Binding, func(string) error) Worker
type handler struct{ newWorker Factory }

// No interactive or fallback run mode. Service impersonation, untrusted
// installation or a malformed binding are hard failures before credentials.
func RunService(factory Factory) error {
	inService, err := svc.IsWindowsService()
	if err != nil || !inService || factory == nil {
		return ErrSetup
	}
	return svc.Run(Name, handler{factory})
}
func identity() (uint32, bool) {
	exe, err := os.Executable()
	if err != nil || !strings.EqualFold(exe, expectedPath()) {
		return 0, false
	}
	path, ok := windowsfull.BackgroundImage()
	if !ok || !strings.EqualFold(exe, path) {
		return 0, false
	}
	sid, err := virtualSID()
	if err != nil {
		return 0, false
	}
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || !sid.Equals(u.User.Sid) {
		return 0, false
	}
	pid := windows.GetCurrentProcessId()
	s, err := openService(0)
	if err != nil {
		return 0, false
	}
	_, st, err := checked(s)
	// SCM may not yet have published a process ID in START_PENDING.
	if s.Close() != nil || err != nil || !(st.ProcessId == pid || st.State == svc.StartPending && st.ProcessId == 0) || (st.State != svc.StartPending && st.State != svc.Running) {
		return 0, false
	}
	return pid, true
}

func (h handler) Execute(args []string, r <-chan svc.ChangeRequest, out chan<- svc.Status) (bool, uint32) {
	out <- svc.Status{State: svc.StartPending, WaitHint: 15000}
	if len(args) != 1 || !strings.EqualFold(args[0], Name) {
		return false, windowsError()
	}
	pid, ok := identity()
	if !ok {
		return false, windowsError()
	}
	var b Binding
	var last pulse
	if readRecord(baseKey, &b) != nil || !b.Valid() || readRecord(healthKey, &last) != nil ||
		(last != (pulse{}) && (!last.Health.Valid() || last.Health.blocked())) {
		return false, windowsError()
	}
	sup := Supervisor{Run: h.newWorker(b, recordApplication), Publish: func(v Health) error {
		return setRecord(healthKey, pulse{PID: pid, Health: v})
	}}
	return handle(sup, r, out, 25*time.Second)
}

func windowsError() uint32 { return uint32(windows.ERROR_INVALID_DATA) }

// handle owns a single worker. Stop requests are acknowledged immediately
// and never require a second start to release an abandoned profile lock.
func handle(s Supervisor, r <-chan svc.ChangeRequest, out chan<- svc.Status, grace time.Duration) (bool, uint32) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan error, 1)
	go func() { finished <- s.Serve(ctx) }()
	status := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	out <- status
	for {
		select {
		case <-finished:
			return false, windowsError()
		case req, ok := <-r:
			if !ok || req.Cmd == svc.Stop || req.Cmd == svc.Shutdown {
				out <- svc.Status{State: svc.StopPending, WaitHint: uint32(grace / time.Millisecond)}
				cancel()
				timer := time.NewTimer(grace)
				defer timer.Stop()
				select {
				case <-finished:
					return false, 0
				case <-timer.C:
					return false, uint32(windows.ERROR_TIMEOUT)
				}
			}
			if req.Cmd == svc.Interrogate {
				out <- status
			}
		}
	}
}
