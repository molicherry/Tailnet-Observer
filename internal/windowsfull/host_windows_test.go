package windowsfull

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

func TestMissingBackendNeverReportsRunning(t *testing.T) {
	status := make(chan svc.Status, 2)
	h := service{parent: t.Context()}
	specific, code := h.Execute(nil, nil, status)
	if specific || code != uint32(windows.ERROR_NOT_SUPPORTED) || len(status) != 1 || (<-status).State != svc.StartPending {
		t.Fatalf("SCM exit code %d, expected start failure with no ready state", code)
	}
}

func TestServiceControls(t *testing.T) {
	for _, tc := range []struct {
		name        string
		command     svc.Cmd
		shutdownErr error
		code        uint32
	}{
		{"stop", svc.Stop, nil, 0},
		{"shutdown", svc.Shutdown, context.Canceled, 0},
		{"backend error", svc.Stop, errors.New("backend cleanup failed"), uint32(windows.ERROR_EXCEPTION_IN_SERVICE)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				requests := make(chan svc.ChangeRequest)
				status := make(chan svc.Status)
				result := make(chan uint32, 1)
				initialized := make(chan struct{})
				h := service{parent: t.Context(), run: func(ctx context.Context, ready chan<- struct{}) error {
					<-initialized
					ready <- struct{}{}
					<-ctx.Done()
					return tc.shutdownErr
				}}
				go func() {
					_, code := h.Execute(nil, requests, status)
					result <- code
				}()
				first := <-status
				if first.State != svc.StartPending || first.Accepts != 0 || first.WaitHint == 0 {
					t.Fatal(first)
				}
				requests <- svc.ChangeRequest{Cmd: svc.Interrogate}
				if current := <-status; current != first {
					t.Fatal("reported ready before backend initialization")
				}
				close(initialized)
				running := <-status
				if running.State != svc.Running || running.Accepts != svc.AcceptStop|svc.AcceptShutdown {
					t.Fatal(running)
				}
				requests <- svc.ChangeRequest{Cmd: svc.Interrogate}
				if current := <-status; current != running {
					t.Fatal("incorrect interrogation state")
				}
				requests <- svc.ChangeRequest{Cmd: tc.command}
				if stop := <-status; stop.State != svc.StopPending || stop.Accepts != 0 || stop.WaitHint == 0 {
					t.Fatal(stop)
				}
				if code := <-result; code != tc.code {
					t.Fatalf("got exit code %d, expected %d", code, tc.code)
				}
			})
		})
	}
}

func TestServiceStartupDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := service{parent: t.Context(), run: func(ctx context.Context, _ chan<- struct{}) error {
			<-ctx.Done()
			return ctx.Err()
		}}
		status := make(chan svc.Status, 3)
		_, code := h.Execute(nil, nil, status)
		if code != uint32(windows.ERROR_SERVICE_REQUEST_TIMEOUT) || len(status) != 2 || (<-status).State != svc.StartPending || (<-status).State != svc.StopPending {
			t.Fatalf("initialization timeout did not stop cleanly, code %d", code)
		}
	})
}

func TestBackendExitDuringStartup(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code uint32
	}{
		{errors.New("init failed"), uint32(windows.ERROR_EXCEPTION_IN_SERVICE)},
		{nil, uint32(windows.ERROR_PROCESS_ABORTED)},
	} {
		h := service{parent: t.Context(), run: func(context.Context, chan<- struct{}) error {
			return tc.err
		}}
		status := make(chan svc.Status, 3)
		_, code := h.Execute(nil, nil, status)
		if code != tc.code || len(status) != 1 || (<-status).State != svc.StartPending {
			t.Fatalf("unexpected startup result: %d, want %d", code, tc.code)
		}
	}
}

func TestCancellationBoundsShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		parent, cancel := context.WithCancel(t.Context())
		defer cancel()
		release := make(chan struct{})
		defer close(release)
		h := service{parent: parent, run: func(ctx context.Context, ready chan<- struct{}) error {
			ready <- struct{}{}
			<-ctx.Done()
			<-release
			return ctx.Err()
		}}
		status := make(chan svc.Status)
		result := make(chan uint32, 1)
		go func() {
			_, code := h.Execute(nil, nil, status)
			result <- code
		}()
		if (<-status).State != svc.StartPending || (<-status).State != svc.Running {
			t.Fatal("expected initialized backend")
		}
		cancel()
		if (<-status).State != svc.StopPending || <-result != uint32(windows.ERROR_SERVICE_REQUEST_TIMEOUT) {
			t.Fatal("shutdown timed out without reporting failure")
		}
	})
}

func TestCanceledOperations(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Inspect(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("inspect failed to propagate cancellation: %v", err)
	}
	if err := RunService(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("service failed to propagate cancellation: %v", err)
	}
}
