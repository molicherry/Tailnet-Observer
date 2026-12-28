package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/derpipc"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

type historyMemory struct {
	mu            sync.Mutex
	files         map[string][]byte
	fail, corrupt string
}

func (m *historyMemory) read(ctx context.Context, name string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.files[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	return bytes.Clone(b), ctx.Err()
}

func (m *historyMemory) publish(ctx context.Context, name string, b []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, found := m.files[name]; found {
		return os.ErrExist
	}
	if m.fail != "" && strings.HasPrefix(name, m.fail) {
		return os.ErrPermission
	}
	m.files[name] = bytes.Clone(b)
	if m.corrupt != "" && strings.HasPrefix(name, m.corrupt) {
		m.files[name][0] ^= 1
	}
	return nil
}

func recordBytes(t *testing.T, data any) []byte {
	t.Helper()
	b, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func historyData(t *testing.T) (State, d.Report) {
	t.Helper()
	m, clock, r := harness(t)
	p := proposal(t, m, r, "healthcheck")
	_, err := m.Decide(t.Context(), d.Decision{ID: p.ID, Digest: p.Digest, Action: "approve"})
	if err != nil {
		t.Fatal(err)
	}
	last := p.Result("completed")
	next, err := m.Poll(t.Context(), r.Node, d.Poll{Report: r, Last: &last})
	if err != nil || next != nil {
		t.Fatal("healthcheck did not finish", err)
	}
	if _, err := m.Draft(t.Context(), d.Draft{Action: "stop", Node: r.Node, Revision: r.Revision}); err == nil {
		t.Fatal("replay fence in the issuing second was lost")
	}
	*clock += 1
	stop := proposal(t, m, r, "stop")
	if _, err := m.Decide(t.Context(), d.Decision{ID: stop.ID, Digest: stop.Digest, Action: "reject"}); err != nil {
		t.Fatal(err)
	}
	return m.View(), r
}

func TestHistoryCopyRequiresFreshRunnerAndNewApproval(t *testing.T) {
	c := t.Context()
	source, r := historyData(t)
	original := recordBytes(t, source)
	fs := &historyMemory{files: map[string][]byte{controlFile: bytes.Clone(original)}}
	saved, err := runHistory(c, fs, []string{"create"})
	if err != nil || saved.Operation != "create" || saved.Nodes != 1 || saved.Plans != 2 || saved.Entries != 5 || saved.Format != historyVersion {
		t.Fatal(saved, err)
	}
	name := "history-" + saved.ID + ".json"
	b := fs.files[name]
	if historyDigest(b) != saved.ID || !d.Digest(saved.ID) || !bytes.Equal(original, fs.files[controlFile]) {
		t.Fatal("source or receipt mismatch")
	}
	for _, value := range []string{r.Endpoint, "endpoint", "counters", "checked", "since", "sent_packets"} {
		if bytes.Contains(b, []byte(value)) {
			t.Fatal("live evidence retained")
		}
	}
	for _, value := range []string{r.Node, r.Revision, source.Data.Plans[0].ID, source.Data.Plans[0].Digest} {
		if bytes.Contains(recordBytes(t, saved), []byte(value)) {
			t.Fatal("operator details in receipt")
		}
	}
	if _, err := runHistory(c, fs, []string{"create"}); !errors.Is(err, os.ErrExist) {
		t.Fatal("overwrote snapshot", err)
	}
	// A lost source must not prevent isolated readback or be recreated.
	delete(fs.files, controlFile)
	for _, cmd := range []string{"verify", "restore-copy"} {
		got, err := runHistory(c, fs, []string{cmd, saved.ID})
		if err != nil || got.Operation != cmd || got.ID != saved.ID || len(fs.files[controlFile]) != 0 {
			t.Fatal(got, err)
		}
	}
	if _, err := runHistory(c, fs, []string{"restore-copy", saved.ID}); !errors.Is(err, os.ErrExist) {
		t.Fatal("overwrote recovery", err)
	}
	var state State
	if err := derpipc.Decode(fs.files["control-"+saved.ID+".restore"], &state); err != nil {
		t.Fatal(err)
	}
	if !state.Data.Valid() || !slices.Equal(state.Data.Plans, source.Data.Plans) || !slices.Equal(state.Audit, source.Audit) ||
		state.Data.Nodes[0].State != "unavailable" || state.Data.Nodes[0].Seen != source.Data.Nodes[0].Seen {
		t.Fatal("history lost or observations forged")
	}
	m := &Manager{state: state, now: func() time.Time { return time.Unix(state.Data.Now+1, 0) }, save: func(context.Context, State) error { return nil }}
	for _, p := range state.Data.Plans {
		for _, verb := range []string{"approve", "commit", "reject"} {
			if _, err := m.Decide(c, d.Decision{ID: p.ID, Digest: p.Digest, Action: verb}); err == nil {
				t.Fatal("replayed", verb)
			}
		}
	}
	for _, verb := range []string{"preflight", "healthcheck", "stop", "start"} {
		if _, err := m.Draft(c, d.Draft{Node: r.Node, Revision: r.Revision, Action: verb}); err == nil {
			t.Fatal("historical target accepted", verb)
		}
	}
	if next, err := m.Poll(c, r.Node, d.Poll{Report: r}); err != nil || next != nil {
		t.Fatal("reissued historical instruction", err)
	}
	newPlan := proposal(t, m, r, "stop")
	if newPlan.Phase != "awaiting_approval" || newPlan.ID == source.Data.Plans[1].ID {
		t.Fatal("lost independent approval boundary")
	}
}

func TestHistoryRefusesUnresolvedAndCorruptState(t *testing.T) {
	s, r := historyData(t)
	m, _, _ := harness(t)
	p := proposal(t, m, r, "stop")
	for _, phase := range []string{"awaiting_approval", "approved", "awaiting_commit", "confirming", "reconciling", "rollback_pending"} {
		v := m.View()
		next := v.Data.Plans[0]
		if phase != "awaiting_approval" {
			next.Approved = p.Issued
			next.Deadline = next.Approved + int64(d.ConfirmationWindow/time.Second)
		}
		next.Phase = phase
		v.Data.Plans[0] = next
		v.Data.Now = p.Expires + 1000
		if !v.Data.Valid() {
			t.Fatal("invalid pending fixture", phase)
		}
		if _, err := historyOnly(v); err == nil {
			t.Fatal("unresolved plan", phase)
		}
	}
	for name, mutate := range map[string]func(*State){
		"missing target":   func(v *State) { v.Data.Nodes = nil },
		"no audit":         func(v *State) { v.Audit = nil },
		"audit overflow":   func(v *State) { v.Audit = make([]Entry, maxAudit+1) },
		"duplicate plan":   func(v *State) { v.Data.Plans = append(v.Data.Plans, v.Data.Plans[0]) },
		"wrong digest":     func(v *State) { v.Data.Plans[0].Digest = d.Hash("different") },
		"wrong actor":      func(v *State) { v.Audit[1].Actor = "server" },
		"alien field":      func(v *State) { v.Audit[0].Phase = "ready" },
		"forged event":     func(v *State) { v.Audit[1].Digest = d.Hash("other") },
		"replay":           func(v *State) { v.Audit = append(v.Audit, v.Audit[2]) },
		"incomplete":       func(v *State) { v.Audit = v.Audit[:4] },
		"mismatch":         func(v *State) { v.Audit[2].Phase = "failed" },
		"unknown target":   func(v *State) { v.Audit[0].Node = "other" },
		"invalid rollback": func(v *State) { v.Data.Plans[0].Phase = "rolled_back"; v.Audit[2].Phase = "rolled_back" },
	} {
		t.Run(name, func(t *testing.T) {
			v := s.clone()
			mutate(&v)
			fs := &historyMemory{files: map[string][]byte{controlFile: recordBytes(t, v)}}
			if got, err := runHistory(t.Context(), fs, []string{"create"}); err == nil || got != (HistoryReceipt{}) || len(fs.files) != 1 {
				t.Fatal("accepted inconsistent history", got, err)
			}
		})
	}
}

func TestHistoryNoDisclosureOrSideEffectsOnFailure(t *testing.T) {
	s, r := historyData(t)
	clean, err := historyOnly(s)
	if err != nil {
		t.Fatal(err)
	}
	envelope := historyRecord{Format: historyVersion, History: clean}
	id := historyDigest(recordBytes(t, envelope))
	original := recordBytes(t, s)
	newFS := func() *historyMemory {
		return &historyMemory{files: map[string][]byte{controlFile: bytes.Clone(original)}}
	}
	for _, args := range [][]string{nil, {"new"}, {"restore-copy", "../control.json"}, {"verify", strings.ToUpper(id)}, {"create", id}, {"verify", id, "other"}, {"restore-live", id}, {"verify"}} {
		if got, err := runHistory(t.Context(), nil, args); err == nil || got != (HistoryReceipt{}) {
			t.Fatal("unexpected command", got)
		}
	}
	mismatches := [][]byte{
		recordBytes(t, historyRecord{Format: "other", History: clean}),
		recordBytes(t, historyRecord{Format: historyVersion, History: s}),
		recordBytes(t, historyRecord{Format: historyVersion, History: State{}}),
		original, append(recordBytes(t, envelope), ' '), []byte(`{"format":"wrong","format":"wrong"}`), bytes.Repeat([]byte("x"), d.MaxWire+1),
	}
	for _, data := range mismatches {
		digest := historyDigest(data)
		fs := &historyMemory{files: map[string][]byte{"history-" + digest + ".json": data}}
		if got, err := runHistory(t.Context(), fs, []string{"restore-copy", digest}); err == nil || got != (HistoryReceipt{}) || len(fs.files) != 1 {
			t.Fatal("invalid history accepted")
		}
	}
	bad := newFS()
	bad.files[controlFile] = append(original, ' ')
	if _, err := runHistory(t.Context(), bad, []string{"create"}); err == nil {
		t.Fatal("accepted noncanonical source")
	}
	for _, failure := range []string{"history-", "control-"} {
		for _, mode := range []string{"fault", "readback"} {
			fs := newFS()
			args := []string{"create"}
			if failure == "control-" {
				if _, err := runHistory(t.Context(), fs, args); err != nil {
					t.Fatal(err)
				}
				args = []string{"restore-copy", id}
			}
			if mode == "fault" {
				fs.fail = failure
			} else {
				fs.corrupt = failure
			}
			if got, err := runHistory(t.Context(), fs, args); err == nil || got != (HistoryReceipt{}) || !bytes.Equal(original, fs.files[controlFile]) {
				t.Fatal("fault ignored", failure, mode)
			}
		}
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := runHistory(cancelled, nil, []string{"create"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	m, _, _ := harness(t)
	for _, call := range []func(context.Context, []byte) (any, error){m.dashboard, m.admin, m.Runner(r.Node)} {
		if _, err := call(t.Context(), []byte(`{"backup":"create"}`)); err == nil {
			t.Fatal("backup accepted over IPC")
		}
	}
}

func TestHistoryPublicationHasOneWinner(t *testing.T) {
	s, _ := historyData(t)
	fs := &historyMemory{files: map[string][]byte{controlFile: recordBytes(t, s)}}
	var wg sync.WaitGroup
	var wins atomic.Int32
	for range 12 {
		wg.Go(func() {
			if _, err := runHistory(t.Context(), fs, []string{"create"}); err == nil {
				wins.Add(1)
			} else if !errors.Is(err, os.ErrExist) {
				t.Errorf("unexpected publication failure: %v", err)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 || len(fs.files) != 2 {
		t.Fatal("publication was not exclusive")
	}
}

func TestHistoryRotationAndReadIsolation(t *testing.T) {
	m, clock, r := harness(t)
	c := t.Context()
	for i := 0; i < d.MaxPlans+20; i++ {
		*clock += 1
		r.Checked = *clock
		if _, err := m.Poll(c, r.Node, d.Poll{Report: r}); err != nil {
			t.Fatal(err)
		}
		v, err := m.Draft(c, d.Draft{Node: r.Node, Action: "healthcheck", Revision: r.Revision})
		if err != nil {
			t.Fatal(err)
		}
		p := v.Plans[len(v.Plans)-1]
		v.Plans[0].Action = "invalid"
		v.Nodes[0].Counters.Out = 1234
		out, err := m.Decide(c, d.Decision{ID: p.ID, Digest: p.Digest, Action: "approve"})
		if err != nil {
			t.Fatal(err)
		}
		out.Plans[0].Phase = "completed"
		out.Nodes[0].Counters.In = 4321
		done := p.Result("completed")
		if _, err := m.Poll(c, r.Node, d.Poll{Report: r, Last: &done}); err != nil {
			t.Fatal(err)
		}
	}
	s := m.View()
	if len(s.Audit) != maxAudit || len(s.Data.Plans) != d.MaxPlans || *s.Data.Nodes[0].Counters != (d.Counters{}) {
		t.Fatal("wrong ring or leaked mutable response")
	}
	if _, err := historyOnly(s); err != nil {
		t.Fatal("lost valid history during rotation", err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 40 {
				v := m.View()
				v.Data.Nodes[0].Counters.In++
				v.Data.Plans[0].Action = "other"
				v.Audit[0].Actor = "other"
			}
		})
	}
	wg.Go(func() {
		for range 40 {
			r.Counters.Out++
		}
	})
	wg.Wait()
	s = m.View()
	if _, err := historyOnly(s); err != nil || *s.Data.Nodes[0].Counters != (d.Counters{}) {
		t.Fatal("caller changed the durable state", err)
	}
}

func TestHistoryTrialMayOnlyBeArchivedAfterReconciliation(t *testing.T) {
	for _, confirm := range []bool{false, true} {
		name := "rollback"
		if confirm {
			name = "confirm"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			m, clock, original := harness(t)
			p := proposal(t, m, original, "stop")
			decide := func(action string) {
				t.Helper()
				if _, err := m.Decide(ctx, d.Decision{ID: p.ID, Digest: p.Digest, Action: action}); err != nil {
					t.Fatal(err)
				}
			}
			decide("approve")
			deadline := m.View().Data.Plans[0].Deadline
			*clock += 1
			current := original
			current.State = "stopped"
			current.Counters = nil
			current.Endpoint = ""
			current.Checked = *clock
			ready := p.Result("awaiting_commit")
			if _, err := m.Poll(ctx, current.Node, d.Poll{Report: current, Last: &ready}); err != nil {
				t.Fatal(err)
			}
			target, outcome := "rollback_pending", "rolled_back"
			if confirm {
				decide("commit")
				target, outcome = "reconciling", "completed"
			}
			*clock = deadline + 1
			current.Checked = *clock
			if next, err := m.Poll(ctx, current.Node, d.Poll{Report: current}); err != nil || next != nil {
				t.Fatal("trial unexpectedly live", err)
			}
			waiting := m.View()
			if waiting.Data.Plans[0].Phase != target || waiting.Data.Plans[0].Deadline != deadline {
				t.Fatal("lost pending deadline")
			}
			files := &historyMemory{files: map[string][]byte{controlFile: recordBytes(t, waiting)}}
			if _, err := runHistory(ctx, files, []string{"create"}); err == nil {
				t.Fatal("archived pending trial")
			}
			if !confirm {
				current = original
				current.Checked = *clock
			}
			result := p.Result(outcome)
			if next, err := m.Poll(ctx, current.Node, d.Poll{Report: current, Last: &result}); err != nil || next != nil {
				t.Fatal(err)
			}
			files.files[controlFile] = recordBytes(t, m.View())
			info, err := runHistory(ctx, files, []string{"create"})
			if err != nil {
				t.Fatal(err)
			}
			checked, err := readHistory(ctx, files, info.ID)
			if err != nil || checked.Data.Plans[0].Phase != outcome || checked.Data.Plans[0].Deadline != deadline ||
				checked.active(original.Node) != nil || checked.Audit[len(checked.Audit)-1].Actor != "runner" {
				t.Fatal("final result changed in archive", err)
			}
		})
	}
}

func TestHistoryNeverAdvancesTheManagerClock(t *testing.T) {
	m, clock, r := harness(t)
	p := proposal(t, m, r, "stop")
	*clock = p.Expires + 1
	if m.View().Data.Plans[0].Phase != "cancelled" {
		t.Fatal("expected a stale draft")
	}
	f := &historyMemory{files: map[string][]byte{controlFile: recordBytes(t, m.state)}}
	if _, err := runHistory(t.Context(), f, []string{"create"}); err == nil {
		t.Fatal("used a predicted timeout instead of the last durable state")
	}
	r.Checked = *clock
	if _, err := m.Poll(t.Context(), r.Node, d.Poll{Report: r}); err != nil {
		t.Fatal(err)
	}
	f.files[controlFile] = recordBytes(t, m.state)
	if _, err := runHistory(t.Context(), f, []string{"create"}); err != nil {
		t.Fatal("persisted cancellation rejected", err)
	}
}
