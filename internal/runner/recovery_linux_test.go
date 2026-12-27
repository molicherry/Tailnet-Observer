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
