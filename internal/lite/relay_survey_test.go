package lite

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func surveyFixture(t *testing.T) (string, protocol.NamespaceBinding) {
	t.Helper()
	return filepath.Join(t.TempDir(), "echo.sqlite"), protocol.NamespaceBinding{
		TailnetID: "network", LocalNodeID: "local", ServerNodeID: "server", InstanceID: "install",
	}
}

func TestRelaySurveyBudgetSharesCooldown(t *testing.T) {
	path, ns := surveyFixture(t)
	ctx := t.Context()
	scope := ProbeScope(ns)
	db, err := openProbeLedger(ctx, path, scope)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	now := time.Now()
	if n, e := reserveProbe(ctx, db, scope, "busy", ingest.ProbeReasonFocus, now.Add(-time.Minute)); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	if _, e := ReserveLocalSurvey(ctx, path, ns, []string{"open", "busy"}); !errors.Is(e, ErrProbeBudget) {
		t.Fatal(e)
	}
	deadline, e := ReserveLocalSurvey(ctx, path, ns, []string{"open", "other"})
	if e != nil || !deadline.After(now) || deadline.After(time.Now().Add(9*time.Second)) {
		t.Fatal(deadline, e)
	}
	for _, tc := range []struct {
		id   string
		when time.Time
		want int
	}{
		{"new", time.Now(), 0}, {"open", now.Add(4 * time.Minute), 0}, {"other", now.Add(4 * time.Minute), 0}, {"open", now.Add(6 * time.Minute), 4},
	} {
		if n, e := reserveProbe(ctx, db, scope, tc.id, ingest.ProbeReasonRTT, tc.when); e != nil || n != tc.want {
			t.Fatal(tc, n, e)
		}
	}
	if _, e := ReserveLocalSurvey(ctx, path, ns, []string{"after-rewind"}); !errors.Is(e, ErrProbeBudget) {
		t.Fatal(e)
	}
}

func TestRelaySurveyHourlyAndScope(t *testing.T) {
	path, ns := surveyFixture(t)
	ctx := t.Context()
	scope := ProbeScope(ns)
	db, err := openProbeLedger(ctx, path, scope)
	if err != nil {
		t.Fatal(err)
	}
	begin := time.Now().Add(-55 * time.Minute)
	for i := 0; i < ingest.ProbeHourlyLimit-1; i++ {
		n, e := reserveProbe(ctx, db, scope, fmt.Sprintf("peer-%d", i), ingest.ProbeReasonDERP, begin.Add(time.Duration(i)*time.Minute))
		if e != nil || n != i+1 {
			t.Fatal(n, e)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	next := ns
	next.ServerNodeID = "other-server"
	next.InstanceID = "other-install"
	if _, e := ReserveLocalSurvey(ctx, path, next, []string{"a", "b"}); !errors.Is(e, ErrProbeBudget) {
		t.Fatal(e)
	}
	if _, e := ReserveLocalSurvey(ctx, path, next, []string{"a"}); e != nil {
		t.Fatal(e)
	}
	if _, e := ReserveLocalSurvey(ctx, path, ns, []string{"b"}); !errors.Is(e, ErrProbeBudget) {
		t.Fatal(e)
	}
	next.TailnetID = "other-tailnet"
	if _, e := ReserveLocalSurvey(ctx, path, next, []string{"b"}); e == nil || errors.Is(e, ErrProbeBudget) {
		t.Fatal(e)
	}
}

func TestRelaySurveyAllOrNoneConcurrent(t *testing.T) {
	path, ns := surveyFixture(t)
	ctx := t.Context()
	db, e := openProbeLedger(ctx, path, ProbeScope(ns))
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if e := db.Close(); e != nil {
			t.Error(e)
		}
	}()
	for _, ids := range [][]string{nil, {"a", "b", "c"}, {"a", "a"}, {"server"}, {"local"}, {"a", "bad id"}} {
		if _, e := ReserveLocalSurvey(ctx, path, ns, ids); e == nil {
			t.Fatal("accepted invalid plan")
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := ReserveLocalSurvey(canceled, path, ns, []string{"a"}); e == nil {
		t.Fatal("accepted canceled task")
	}
	var wins atomic.Int32
	var g sync.WaitGroup
	for i := 0; i < 6; i++ {
		g.Go(func() {
			if _, err := ReserveLocalSurvey(ctx, path, ns, []string{fmt.Sprintf("a%d", i), fmt.Sprintf("b%d", i)}); err == nil {
				wins.Add(1)
			}
		})
	}
	g.Wait()
	var rows int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sessions").Scan(&rows); err != nil || rows != 2 || wins.Load() != 1 {
		t.Fatal(rows, wins.Load(), err)
	}
}
