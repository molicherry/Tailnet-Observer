package runner

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/derpipc"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

func TestReopenPrivateTrial(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "trial.json")
	r, p := trial()
	ctx := t.Context()
	g, err := OpenGuard(path, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := g.Step(ctx, p.Approved, r, d.Task{Plan: &p}); err != nil {
		t.Fatal(err)
	}
	resumed, err := OpenGuard(path, false)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.journal.Trial == nil || resumed.journal.desired() {
		t.Fatal("lost pending stop")
	}
	if enabled, last, e := resumed.Step(ctx, p.Deadline, r, d.Task{}); e != nil || !enabled || last == nil || last.Phase != "rolled_back" {
		t.Fatal("failed recovery")
	}
	again, err := OpenGuard(path, false)
	if err != nil || !again.journal.Enabled || again.journal.Trial != nil {
		t.Fatal("rollback not durable", err)
	}
	last := p.Result("awaiting_commit")
	for _, bad := range []Journal{
		{HighWater: -1},
		{Last: &d.Result{}},
		{Enabled: true, Trial: &p, HighWater: p.Issued},
		{Enabled: true, Trial: &p, HighWater: p.Issued + 1, Last: &last},
		{Enabled: false, Trial: &p, HighWater: p.Issued, Last: &last},
	} {
		if err := derpipc.Save(ctx, path, bad); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenGuard(path, true); err == nil {
			t.Fatal("corrupt trial accepted")
		}
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenGuard(path, true); err == nil {
		t.Fatal("insecure journal accepted")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := derpipc.Save(cancelled, path, Journal{}); err == nil {
		t.Fatal("ignored cancellation")
	}
}

func TestRollbackRetryAfterWriteRefusal(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "trial.json")
	g, err := OpenGuard(path, true)
	if err != nil {
		t.Fatal(err)
	}
	r, p := trial()
	ctx := t.Context()
	if on, _, err := g.Step(ctx, 111, r, d.Task{Plan: &p}); err != nil || on {
		t.Fatal("start protected stop")
	}
	// A directory which no longer has private permissions must block
	// Save even for privileged test users. There are no real credentials.
	if err := os.Chmod(dir, 0710); err != nil {
		t.Fatal(err)
	}
	unverified := r
	unverified.Checked, unverified.State, unverified.Counters = 113, "unverified", nil
	if on, last, err := g.Step(ctx, 113, unverified, d.Task{}); !on || last != nil || err != derpipc.ErrDenied {
		t.Fatal("failed rollback write should keep original enabled state only")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var disk Journal
	if err := derpipc.Load(path, &disk); err != nil || disk.Trial == nil || disk.Last == nil || disk.Last.Phase != "awaiting_commit" {
		t.Fatal("unexpected on-disk state after rejected write")
	}
	r.Checked = 115
	if on, last, err := g.Step(ctx, 115, r, d.Task{Plan: &p}); !on || err != nil || last == nil || last.Phase != "rolled_back" || !last.Matches(p) {
		t.Fatal("replay took priority over rollback")
	}
	reopened, err := OpenGuard(path, false)
	if err != nil || reopened.journal.Trial != nil || !reopened.journal.Enabled || reopened.journal.HighWater != p.Issued {
		t.Fatal("rollback was not durable")
	}
	r.Checked = 119
	if on, last, err := reopened.Step(ctx, 119, r, d.Task{Plan: &p}); !on || err != nil || last == nil || last.Phase != "rolled_back" || !last.Matches(p) {
		t.Fatal("restarted guard replayed a rolled-back trial")
	}
}
