package linuxupdate

import (
	"bytes"
	_ "embed"
	"fmt"
	"os"
	"strings"
	"testing"
)

// An archived 22a inventory, without binaries, credentials or network state.
//
//go:embed testdata/22a.sha256
var inventory22a []byte

func TestLegacyCollectorInventory(t *testing.T) {
	from, e := SourceDigests(inventory22a, Legacy)
	if e != nil || len(from) != 24 || SHA(inventory22a) != legacy22a {
		t.Fatal("the archived layout must remain byte exact")
	}
	if _, e := Digests(inventory22a); e == nil {
		t.Fatal("old layout as candidate")
	}
	if _, e := SourceDigests(inventory22a, Current); e == nil {
		t.Fatal("old layout with new version")
	}
	const path = "systemd/observer-agent-full.service"
	current, err := os.ReadFile("../../deploy/full/" + path)
	old, other := os.ReadFile("../../cmd/observer-migrate/testdata/agent-22a.service")
	if err != nil || other != nil || SHA(current) != CurrentAgentUnit || SHA(old) != from[path] || SHA(old) != LegacyAgentUnit ||
		!bytes.Equal(bytes.Replace(old, []byte("Type=exec\n"), []byte("Type=exec\nNotifyAccess=main\n"), 1), current) {
		t.Fatal("collector unit delta needs a new review")
	}
	var next bytes.Buffer
	for _, name := range Members() {
		sum := SHA([]byte("new-" + name))
		if strings.HasPrefix(name, "systemd/") {
			body, err := os.ReadFile("../../deploy/full/" + name)
			if err != nil {
				t.Fatal(err)
			}
			sum = SHA(body)
		}
		fmt.Fprintf(&next, "%s  %s\n", sum, name)
	}
	raw := next.Bytes()
	_, r := fixture()
	a := r.Approval
	a.From = legacy22a
	a.To = SHA(raw)
	if !a.UpdatesAgentUnit() || a.Matches(inventory22a, raw) != nil {
		t.Fatal("missing migration path")
	}
	// A signature for some other exact bytes still cannot authorize a
	// shortened layout, strip license files or change a different unit.
	for _, edited := range [][]byte{
		bytes.Replace(inventory22a, []byte(from["BUILD.txt"]), []byte(a.To), 1),
		bytes.Replace(inventory22a, []byte(LegacyAgentUnit), []byte(CurrentAgentUnit), 1),
		bytes.Replace(inventory22a, []byte("licenses/Go-LICENSE"), []byte("licenses/LICENSE"), 1),
	} {
		bad := a
		bad.From = SHA(edited)
		if bad.UpdatesAgentUnit() || bad.Matches(edited, raw) == nil {
			t.Fatal("other legacy layout")
		}
	}
	for _, name := range Members() {
		if !strings.HasPrefix(name, "systemd/") && name != "licenses/LICENSE" && name != "licenses/NOTICE" {
			continue
		}
		sums, err := Digests(raw)
		if err != nil {
			t.Fatal(err)
		}
		replacement := a.From
		if name == path {
			replacement = LegacyAgentUnit
		}
		edited := bytes.Replace(raw, []byte(sums[name]), []byte(replacement), 1)
		if strings.HasPrefix(name, "licenses/") {
			edited = bytes.Replace(raw, []byte(sums[name]+"  "+name+"\n"), nil, 1)
		}
		bad := a
		bad.To = SHA(edited)
		if bad.Matches(inventory22a, edited) == nil {
			t.Fatal("changed target accepted:", name)
		}
	}
}

func TestAgentUnitRecoveryOrdering(t *testing.T) {
	m, r := fixture()
	if _, e := r.AgentPlan(false, LegacyAgentUnit, CurrentAgentUnit); e == nil {
		t.Fatal("ordinary upgrade can change a unit")
	}
	r.Approval.From = legacy22a
	plan := func(swapped, newUnit bool, want AgentStep, reject bool) {
		t.Helper()
		a, b := LegacyAgentUnit, CurrentAgentUnit
		if newUnit {
			a, b = b, a
		}
		step, e := r.AgentPlan(swapped, a, b)
		if (e != nil) != reject || !reject && step != want {
			t.Fatalf("stage %s kits %t units %t step %d err=%v", r.Stage, swapped, newUnit, step, e)
		}
		for _, unsafe := range []string{"", a, SHA([]byte("other"))} {
			if _, e := r.AgentPlan(swapped, a, unsafe); e == nil {
				t.Fatal("bad retained file")
			}
		}
	}
	plan(false, false, KeepAgentUnit, false)
	plan(false, true, 0, true)
	r.Start, r.Before = m.clock, SHA([]byte("backup"))
	r.Stage, r.Retries = Recovering, 1
	plan(false, false, KeepAgentUnit, false)
	plan(false, true, 0, true)
	plan(true, true, 0, true)
	r.Stage, r.Retries, r.Quiescent = Exchanging, 0, SHA([]byte("stopped"))
	plan(false, false, SwapAgentUnit, false)
	plan(false, true, 0, true)
	plan(true, false, 0, true)
	r.Stage = Starting
	plan(true, true, KeepAgentUnit, false)
	plan(true, false, 0, true)
	r.Stage, r.Retries = Recovering, 1
	plan(true, true, KeepAgentUnit, false)
	plan(true, false, 0, true)
	plan(false, true, SwapAgentUnit, false)
	plan(false, false, ReloadAgentUnit, false)
	r.Stage = Restored
	plan(false, true, 0, true)
}
