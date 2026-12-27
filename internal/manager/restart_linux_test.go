package manager

import (
	"os"
	"path/filepath"
	"testing"

	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

func TestPersistedDecisionsAreBoundToTheLocalOperator(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "control.json")
	m, e := Open(path)
	if e != nil {
		t.Fatal(e)
	}
	_, _, r := harness(t)
	r.Checked = m.View().Data.Now
	r.Since = r.Checked
	if _, err := m.Poll(t.Context(), r.Node, d.Poll{Report: r}); err != nil {
		t.Fatal(err)
	}
	p := proposal(t, m, r, "preflight")
	second, e := Open(path)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := second.Decide(t.Context(), d.Decision{Action: "approve", ID: p.ID, Digest: p.Digest}); e != nil {
		t.Fatal(e)
	}
	third, e := Open(path)
	if e != nil {
		t.Fatal(e)
	}
	if s := third.View(); len(s.Data.Nodes) != 1 || len(s.Data.Plans) != 1 || len(s.Audit) != 2 || s.Audit[1].Actor != "operator" || s.Data.Plans[0].Phase != "approved" {
		t.Fatal("decision lost across restart")
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("permissions ignored")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"{}", "{", "{\"data\":{\"nodes\":[],\"plans\":[],\"now\":0},\"audit\":[]}"} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(path); err == nil {
			t.Fatal("opened incomplete record")
		}
	}
}
