//go:build !linux

package runner

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/derpipc"
)

// No Unix credentials are available on these systems. The loop should
// diagnose an unavailable service at a bounded rate and honor cancellation.
func TestRunnerWithoutLocalSockets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		cycles := 0
		result := make(chan error, 1)
		go func() {
			result <- Run(ctx, "primary", LocalPull, func(ok bool) {
				if ok {
					t.Error("indicated success without credentials")
				}
				cycles++
			})
		}()
		synctest.Wait()
		time.Sleep(21 * time.Second)
		synctest.Wait()
		cancel()
		if err := <-result; err != nil {
			t.Fatal(err)
		}
		if cycles != 3 {
			t.Fatalf("expected exactly 3 checks, got %d", cycles)
		}
		if _, err := OpenGuard(t.TempDir(), true); !errors.Is(err, derpipc.ErrDenied) {
			t.Fatal("accepted unverified storage")
		}
	})
}
