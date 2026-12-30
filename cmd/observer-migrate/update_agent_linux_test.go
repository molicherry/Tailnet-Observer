//go:build linux && amd64 && integration && migrationlab

package main

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	up "github.com/molicherry/Tailnet-Observer/internal/linuxupdate"
)

// Only a fixed public unit from the archived package. It is never installed
// or run. Both filenames and the system manager are local to this test.
//
//go:embed testdata/agent-22a.service
var priorCollectorUnit []byte

func TestLinuxUpdateAgentUnitExchange(t *testing.T) {
	ctx, dir := t.Context(), labDir(t)
	id := strings.Repeat("c", 32)
	r := up.Record{
		Schema: 1, ID: id, Stage: up.Prepared,
		Approval: up.Approval{FromCore: up.Legacy, ToCore: up.Current, From: "c9f4a774c0882671b3c554d02e8eb79e60b8ebcbb3b0bf2483bb83b2b35e71a6",
			To: up.SHA([]byte("candidate")), Version: "25h", Format: up.Format, Sequence: 1, Issued: 1, Expires: 3600},
		Baseline: up.Baseline{Fingerprint: up.SHA([]byte("prior")), OldInvocation: strings.Repeat("b", 32)},
	}
	u, err := unitFiles(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unitFiles(dir, "../other"); err == nil {
		t.Fatal("unsafe transaction id")
	}
	src := filepath.Join(dir, "incoming")
	fresh := bytes.Replace(priorCollectorUnit, []byte("Type=exec\n"), []byte("Type=exec\nNotifyAccess=main\n"), 1)
	if writeExclusive(u.active, 0644, priorCollectorUnit) != nil || writeExclusive(src, 0644, fresh) != nil ||
		u.stage(ctx, src) != nil || u.stage(ctx, src) == nil {
		t.Fatal("unit staging or replacement")
	}
	loaded := up.LegacyAgentUnit
	calls := 0
	interrupt := false
	s := services{run: func(ctx context.Context, args ...string) ([]byte, error) {
		if ctx.Err() != nil || len(args) != 1 || args[0] != "daemon-reload" {
			t.Fatal("unexpected service operation")
		}
		calls++
		if interrupt {
			return nil, errors.New("interrupted reload")
		}
		digest, err := unitDigest(u.active)
		loaded = digest
		return nil, err
	}}
	if e := u.apply(ctx, r, false, s); e != nil || calls != 0 {
		t.Fatal("readiness changed a unit", e)
	}
	r.Start = up.Clock{Boot: up.SHA([]byte("boot")), Uptime: time.Hour, UTC: 100}
	r.Before, r.Quiescent = up.SHA([]byte("before")), up.SHA([]byte("stopped"))
	r.Stage = up.Exchanging
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if u.apply(cancelled, r, false, s) == nil || calls != 0 {
		t.Fatal("cancelled exchange")
	}
	interrupt = true
	if e := u.apply(ctx, r, false, s); !errors.Is(e, errManager) || calls != 1 {
		t.Fatal("lost forward reload", e)
	}
	a, b, e := u.pair()
	if e != nil || a != up.CurrentAgentUnit || b != up.LegacyAgentUnit || loaded != up.LegacyAgentUnit {
		t.Fatal("forward boundary")
	}
	if e := u.apply(ctx, r, false, s); e == nil || calls != 1 {
		t.Fatal("replayed forward")
	}
	r.Stage, r.Retries = up.Recovering, 1
	if e := u.apply(ctx, r, false, s); !errors.Is(e, errManager) || calls != 2 {
		t.Fatal("lost reverse reload", e)
	}
	interrupt = false
	a, b, e = u.pair()
	if e != nil || a != up.LegacyAgentUnit || b != up.CurrentAgentUnit {
		t.Fatal("reverse boundary")
	}
	if e := u.apply(ctx, r, false, s); e != nil || calls != 3 || loaded != up.LegacyAgentUnit {
		t.Fatal("reverse reload not retried", e)
	}
	r.Stage, r.Retries = up.Exchanging, 0
	if e := u.apply(ctx, r, false, s); e != nil || loaded != up.CurrentAgentUnit {
		t.Fatal("exchange", e)
	}
	r.Stage = up.Starting
	if e := u.apply(ctx, r, true, s); e != nil || calls != 4 {
		t.Fatal("ordered startup", e)
	}
	r.Stage, r.Retries = up.Recovering, 1
	if e := u.apply(ctx, r, true, s); e != nil || calls != 4 || loaded != up.CurrentAgentUnit {
		t.Fatal("unit moved before kit", e)
	}
	if e := u.apply(ctx, r, false, s); e != nil || calls != 5 || loaded != up.LegacyAgentUnit {
		t.Fatal("final reload", e)
	}
	other := filepath.Join(dir, "other")
	if os.Link(u.retained, other) != nil || u.apply(ctx, r, false, s) == nil || calls != 5 {
		t.Fatal("shared file accepted")
	}
	if os.Remove(other) != nil || os.WriteFile(u.retained, []byte("changed"), 0644) != nil ||
		u.apply(ctx, r, false, s) == nil || calls != 5 {
		t.Fatal("foreign file accepted")
	}
}
