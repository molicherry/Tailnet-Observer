package main

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"

	"github.com/molicherry/Tailnet-Observer/internal/guardtcp"
	"golang.org/x/sys/unix"
)

// PR_SET_NO_NEW_PRIVS is per task. A goroutine can move to a different
// OS thread between the CLI entry check and fork, especially at boot.
func bbStartUnprivileged(c *exec.Cmd) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) != nil {
		return errBBWriter
	}
	return c.Start()
}

// Start a credential-dropped writer. Only the attended join is tied to
// the short CLI timeout. A long-lived writer owns its independent channel
// until it exits. No network I/O runs on the supervisor's tick.
func (s bbSpec) startWriter(ctx context.Context, pin string, stdout io.Writer) (int, <-chan error, error) {
	if ctx.Err() != nil || len(s.args) < 2 || s.user.uid == 0 || s.user.gid == 0 {
		return 0, nil, errBBWriter
	}
	proof := s.args[0] == "busybox-proof"
	if proof && (pin == "" || s.path != bbUpdateStage+"/observer-agent-full") || !proof && s.path != bbAgent {
		return 0, nil, errBBWriter
	}
	c := s.command(ctx)
	c.Stdout = stdout
	var ch *net.UnixConn
	var child *os.File
	if pin != "" {
		if !digest.MatchString(pin) || (!proof && s.args[0] != "busybox-run" && s.args[0] != "busybox-join") {
			return 0, nil, errBBWriter
		}
		var err error
		ch, child, err = guardtcp.Pair()
		if err != nil {
			return 0, nil, errBBWriter
		}
		c.ExtraFiles = []*os.File{child}
	} else if s.args[0] != "full-run" && s.args[0] != "full-join" {
		return 0, nil, errBBWriter
	}
	if bbStartUnprivileged(c) != nil {
		if ch != nil {
			return 0, nil, errors.Join(errBBWriter, ch.Close(), child.Close())
		}
		return 0, nil, errBBWriter
	}
	done := make(chan error, 1)
	pid := c.Process.Pid
	if ch == nil {
		go func() { done <- c.Wait() }()
		return pid, done, nil
	}
	closeErr := child.Close()
	guardCtx, cancel := context.WithCancel(ctx)
	served := make(chan error, 1)
	go func() {
		e := guardtcp.Serve(guardCtx, ch, pid, s.user.uid, s.user.gid, pin)
		if errors.Is(e, context.Canceled) {
			e = nil
		}
		served <- errors.Join(e, ch.Close())
	}()
	go func() {
		err := c.Wait()
		cancel()
		done <- errors.Join(closeErr, err, <-served)
	}()
	return pid, done, nil
}
