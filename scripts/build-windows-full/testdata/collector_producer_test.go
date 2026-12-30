// SPDX-License-Identifier: BSD-3-Clause

//go:build windows && observer_full && observer_background_lab

// This test is injected only into the staged upstream test package. It never
// starts a real backend or opens any service, control socket or registry key.
package localapi

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/tailscale/go-winio"
	"golang.org/x/sys/windows"
)

func TestObserverFeedProducerLab(t *testing.T) {
	var id [16]byte
	var expected uint32
	if _, err := io.ReadFull(os.Stdin, id[:]); err != nil || id == [16]byte{} {
		t.Fatal("lab id")
	}
	if _, err := fmt.Fscanln(os.Stdin, &expected); err != nil || expected == 0 {
		t.Fatal("lab pid")
	}
	u, e := windows.GetCurrentProcessToken().GetTokenUser()
	if e != nil {
		t.Fatal("lab user")
	}
	path := fmt.Sprintf(`\\.\pipe\Observer-Feed-Lab-%x`, id)
	l, err := winio.ListenPipe(path, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;" + u.User.Sid.String() + ")",
		InputBufferSize: 64, OutputBufferSize: 64 << 10})
	if err != nil {
		t.Fatal("lab listener")
	}
	m, b := observerFeedFixture()
	f := feedTransport{source: m, binding: func() (feedConfig, bool) { return b, true }, client: func(c net.Conn) (uint32, bool) {
		fd, ok := c.(interface{ Fd() uintptr })
		var pid uint32
		if !ok || windows.GetNamedPipeClientProcessId(windows.Handle(fd.Fd()), &pid) != nil || pid != expected {
			return 0, false
		}
		return pid, true
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		defer cancel()
		for i := range 5 {
			c, err := l.Accept()
			if err != nil {
				done <- err
				return
			}
			if err = f.reply(ctx, c); err != nil {
				done <- fmt.Errorf("read %d: %w", i, err)
				return
			}
		}
		done <- nil
	}()
	<-ctx.Done()
	if err := l.Close(); err != nil {
		t.Fatal("lab listener close")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
