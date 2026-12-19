package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/molicherry/Tailnet-Observer/test/testutil"
)

func TestLiteAutoProtectsExistingProfile(t *testing.T) {
	parent := testutil.TempDir(t)
	root := filepath.Join(parent, "private")
	if err := checkLiteDir(root, true); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	p := pairedService(t, "")
	if err := saveCheckedLite(ctx, root, p); err != nil {
		t.Fatal(err)
	}
	// Even a matching profile must stop setup before accessing the installed
	// Tailscale client or opening a private terminal.
	unexpected := func(liveNode, func(fieldPair) error) error {
		t.Fatal("nonempty profile reached setup")
		return nil
	}
	err := withNewLite(ctx, root, false, unexpected)
	if !errors.Is(err, errWriteProfile) {
		t.Fatal("existing pairing was not recognized")
	}
	if err := saveCheckedLite(ctx, root, pairedService(t, "")); !errors.Is(err, errWriteProfile) {
		t.Fatal("replaced an existing pairing")
	}
	for _, role := range []string{"writer", "reader"} {
		if got, err := loadCredential(ctx, root, role); err != nil || got != p.credential(role) {
			t.Fatal("original credential lost")
		}
	}

	orphan := filepath.Join(parent, "orphan")
	if err := checkLiteDir(orphan, true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphan, "pending.sqlite"), []byte("offline"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := withNewLite(ctx, orphan, false, unexpected); !errors.Is(err, errWriteProfile) {
		t.Fatal("attempted to bind an existing queue")
	}
}
