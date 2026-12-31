package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func bbWatchDir(t transaction) string { return bbControl + "/" + t.ID + "/watch" }

func bbGuardProcess(t transaction) (bbProcess, error) {
	if !t.valid() {
		return bbProcess{}, errBBGuard
	}
	data, e := readFile(bbRuntime+"/guard", true, 128)
	if e != nil {
		return bbProcess{}, errBBGuard
	}
	f := strings.Fields(string(data))
	if len(f) != 3 || f[0] != t.ID || !runID.MatchString(f[2]) {
		return bbProcess{}, errBBGuard
	}
	n, e := strconv.Atoi(f[1])
	if e != nil {
		return bbProcess{}, errBBGuard
	}
	p := bbProcess{n, f[2], bbGuardSpec(t)}
	if p.verify() != nil {
		return bbProcess{}, errBBGuard
	}
	return p, nil
}

func bbGuardLive(t transaction) bool {
	_, e := bbGuardProcess(t)
	if e != nil {
		return false
	}
	locked, e := (journal{bbWatchDir(t)}).lock()
	if e == nil {
		if closeFile(locked) != nil {
			return false
		}
		return false
	}
	return errors.Is(e, errBusy)
}

func bbEnsureGuard(parent context.Context, t transaction) error {
	if !t.valid() || t.Phase == restored || t.Phase == rescue {
		return errBBGuard
	}
	if bbGuardLive(t) {
		return nil
	}
	if bbMissing(bbRuntime) && bbPrivateDir(bbRuntime) != nil || safeDir(bbRuntime, true) != nil {
		return errBBGuard
	}
	read, write, e := os.Pipe()
	if e != nil {
		return errBBGuard
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	if d, ok := ctx.Deadline(); !ok || read.SetReadDeadline(d) != nil {
		return errors.Join(errBBGuard, closeFile(read), closeFile(write))
	}
	stop := context.AfterFunc(ctx, func() {
		if read.SetReadDeadline(time.Now()) != nil {
			return
		}
	})
	defer stop()
	p, e := bbGuardSpec(t).launch(ctx, nil, write)
	if closeFile(write) != nil || e != nil {
		return errors.Join(errBBGuard, closeFile(read))
	}
	var b [1]byte
	_, e = io.ReadFull(read, b[:])
	if closeFile(read) != nil || e != nil || b[0] != 1 || p.verify() != nil || !bbGuardLive(t) {
		return errBBGuard
	}
	return ctx.Err()
}

type bbSupervisor struct {
	bbMachine
	state  bbWatchState
	writer bbWriterLoop
}

func (g *bbSupervisor) step(parent context.Context, run string) (done bool, err error) {
	lock, e := g.lock()
	if e != nil {
		return false, e
	}
	defer func() { err = errors.Join(err, closeFile(lock)) }()
	t, e := g.load()
	if e != nil {
		return false, e
	}
	ctx, cancel := context.WithTimeout(parent, 95*time.Second)
	defer cancel()
	return bbDispatch(ctx, g.bbMachine, &t, run, func() error { return g.state.tick(ctx, g, &t, time.Now()) })
}

func (g *bbSupervisor) findCore(ctx context.Context, t transaction) (string, error) {
	if _, on, e := g.boot.read(t.ID); e != nil || !on {
		return "", errBBBoot
	}
	p, e := bbFind(ctx, bbCoreSpec(t))
	return p.instance, e
}

func (g *bbSupervisor) restartCore(ctx context.Context, t transaction) (string, error) {
	p, e := g.launchCore(ctx, t, false)
	return p.instance, e
}

func (g *bbSupervisor) stopWriter(ctx context.Context, t transaction) error {
	return bbStopWriter(ctx, t)
}

func (g *bbSupervisor) runWriter(ctx context.Context, t transaction, verified bool, now time.Time) error {
	return g.writer.step(ctx, t, verified, now)
}

func bbSupervise(ctx context.Context, run string) (err error) {
	if !runID.MatchString(run) || safeDir(bbRuntime, true) != nil {
		return errBBGuard
	}
	// Only a process launched with our anonymous readiness pipe may enter.
	var st unix.Stat_t
	if unix.Fstat(3, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFIFO || st.Uid != 0 {
		return errBBGuard
	}
	ready := os.NewFile(3, "ready")
	if ready == nil {
		return errBBGuard
	}
	unix.CloseOnExec(3)
	g := bbSupervisor{bbMachine: bbNative(false)}
	t, e := g.load()
	if e != nil || t.ID != run || !t.valid() {
		return errors.Join(errBBGuard, closeFile(ready))
	}
	lock, e := (journal{bbWatchDir(t)}).lock()
	if e != nil {
		return errors.Join(errBBGuard, closeFile(ready))
	}
	defer func() { err = errors.Join(err, closeFile(lock)) }()
	self, e := bbIdentifyProcess(os.Getpid(), bbGuardSpec(t))
	if e != nil || bbAtomicWrite(bbRuntime+"/guard", []byte(fmt.Sprintf("%s %d %s\n", run, self.pid, self.instance))) != nil || !bbGuardLive(t) {
		return errors.Join(errBBGuard, closeFile(ready))
	}
	_, e = ready.Write([]byte{1})
	if closeFile(ready) != nil || e != nil {
		return errBBGuard
	}
	last := ""
	for ctx.Err() == nil {
		done, stepErr := g.step(ctx, run)
		if done {
			return stepErr
		}
		state := "ready"
		if stepErr != nil {
			switch {
			case errors.Is(stepErr, errBusy):
				// The CLI owns the journal. No new health check ran.
				state = last
			case errors.Is(stepErr, errRestore):
				state = "recovering"
			case errors.Is(stepErr, errPending), errors.Is(stepErr, errLocal), errors.Is(stepErr, errBBStart):
				state = "waiting-for-core"
			case errors.Is(stepErr, errBBWriter):
				state = "check-monitor"
			default:
				state = "check-system"
			}
		}
		if state != last {
			if e := bbAtomicWrite(bbRuntime+"/health", []byte(run+" "+state+"\n")); e == nil {
				last = state
			} else {
				last = ""
			}
		}
		if bbSleep(ctx, 3*time.Second) != nil {
			break
		}
	}
	return ctx.Err()
}

// rcK never commits or reverts a trial. On the next boot the watchdog
// sees the changed boot clock and restores the original from its journal.
func (m bbMachine) shutdown(ctx context.Context, t transaction) error {
	if !t.valid() {
		return errInvalid
	}
	if _, on, e := m.boot.read(t.ID); e != nil || !on {
		return errBBBoot
	}
	if p, e := bbGuardProcess(t); e == nil {
		if e = p.stop(ctx); e != nil {
			return e
		}
	}
	if e := bbStopWriter(ctx, t); e != nil {
		return e
	}
	p, e := bbFind(ctx, bbCoreSpec(t))
	if e != nil {
		return e
	}
	if p.pid == 0 {
		return nil
	}
	if t.Invocation != "" && p.instance != t.Invocation {
		return errConflict
	}
	return p.stop(ctx)
}
