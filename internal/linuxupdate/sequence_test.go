package linuxupdate

import (
	"context"
	"testing"
)

func TestBoundAdvanceOnly(t *testing.T) {
	h, r := fixture()
	if Begin(context.Background(), h, r) != nil || Confirm(context.Background(), h, r) != nil {
		t.Fatal("commit")
	}
	a := r.Approval
	a.Sequence++
	a.FromCore = Current
	a.From = a.To
	a.To = SHA([]byte("next"))
	a.Version = "25k"
	if !r.CanReplace(a) {
		t.Fatal("subsequent signed upgrade refused")
	}
	for _, change := range []func(*Approval){
		func(a *Approval) { a.Version = "25j" }, func(a *Approval) { a.Version = "24k" },
		func(a *Approval) { a.Version = "v3.1.0" }, func(a *Approval) { a.Sequence-- },
		func(a *Approval) { a.FromCore = Legacy }, func(a *Approval) { a.From = SHA([]byte("unrelated")) },
	} {
		bad := a
		change(&bad)
		if r.CanReplace(bad) {
			t.Fatal("changed basis accepted")
		}
	}
	for _, v := range []string{"", "x\nObserver release 25k\n", "x\nObserver release 25l\n", "x\nObserver release 25j\nObserver release 25j\n", "x\nObserver release 25j", "x\nObserver release v1.2.3-beta.1\n"} {
		if a.Advances([]byte(v)) {
			t.Fatal("downgrade or ambiguous tag", v)
		}
	}
	if !a.Advances([]byte("x\nObserver release 25j\n")) || !r.Approval.Advances([]byte("old kit\n")) {
		t.Fatal("valid upgrade")
	}
}
