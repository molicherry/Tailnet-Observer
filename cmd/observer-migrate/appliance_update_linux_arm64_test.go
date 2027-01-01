//go:build integration && busybox_field

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestBusyBoxUpdateDirectoryExchange(t *testing.T) {
	bbRequireLab(t)
	root := t.TempDir()
	if os.Chmod(root, 0700) != nil {
		t.Fatal("private root")
	}
	old, next := filepath.Join(root, "previous"), filepath.Join(root, "next")
	write := func(dir, name, s string, mode os.FileMode) {
		t.Helper()
		p := dir + "/" + name
		if os.WriteFile(p, []byte(s), mode) != nil || os.Chmod(p, mode) != nil {
			t.Fatal("fixture")
		}
	}
	for _, dir := range []string{old, next} {
		if os.Mkdir(dir, 0755) != nil || os.Chmod(dir, 0755) != nil {
			t.Fatal("root fixture")
		}
		write(dir, "observer-migrate", dir+"op", 0700)
		write(dir, "observer-agent-full", dir+"agent", 0755)
		write(dir, "BUSYBOX.md", "safe", 0644)
	}
	oldOp, oldAgent := hash([]byte(old+"op")), hash([]byte(old+"agent"))
	newOp, newAgent := hash([]byte(next+"op")), hash([]byte(next+"agent"))
	sums := fmt.Sprintf("%s  observer-migrate\n%s  observer-agent-full\n%s  BUSYBOX.md\n", newOp, newAgent, hash([]byte("safe")))
	write(next, "SHA256SUMS", sums, 0644)
	check := func(ctx context.Context, a, b string) error {
		return bbUpdateFiles(ctx, a, b, oldOp, oldAgent, newOp, newAgent)
	}
	if check(t.Context(), old, next) != nil {
		t.Fatal("initial")
	}
	for range 2 {
		if done, e := bbExchangeDirs(old, next); !done || e != nil || check(t.Context(), next, old) != nil || check(t.Context(), old, next) == nil {
			t.Fatal("exchange")
		}
		if done, e := bbExchangeDirs(next, old); !done || e != nil || check(t.Context(), old, next) != nil {
			t.Fatal("restore")
		}
	}
	if done, e := bbExchangeDirs(old, old); e == nil || done {
		t.Fatal("alias")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if check(ctx, old, next) == nil {
		t.Fatal("deadline")
	}
	for _, name := range []string{"observer-migrate", "observer-agent-full", "BUSYBOX.md", "SHA256SUMS"} {
		p := next + "/" + name
		st, e := os.Stat(p)
		buf, err := os.ReadFile(p)
		if err != nil || e != nil {
			t.Fatal("fixture missing")
		}
		write(next, name, "different", st.Mode().Perm())
		if check(t.Context(), old, next) == nil {
			t.Fatal("undetected drift")
		}
		write(next, name, string(buf), st.Mode().Perm())
		if check(t.Context(), old, next) != nil {
			t.Fatal("restore fixture")
		}
	}
	if os.Link(next+"/observer-agent-full", root+"/extra") != nil || check(t.Context(), old, next) == nil {
		t.Fatal("hardlink")
	}
}
