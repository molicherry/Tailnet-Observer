//go:build windows && amd64

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/winsetup"
)

func TestLauncherInputs(t *testing.T) {
	k := winsetup.Keys{Setup: strings.Repeat("12", 32), Installer: strings.Repeat("ab", 32), Migration: strings.Repeat("bc", 32)}
	clean, trial := k, k
	clean.Migration = ""
	trial.Installer = ""
	for _, good := range []options{
		{name: "test", readOnly: true},
		{name: "dual", keys: k, installer: "clean", migration: "trial"},
		{name: "existing-1", keys: trial, migration: "trial"},
		{name: "new_2", keys: clean, installer: "clean"},
	} {
		if !good.valid() {
			t.Fatal("valid inputs rejected")
		}
	}
	for _, bad := range []options{
		{}, {name: "..", readOnly: true}, {name: "con", readOnly: true}, {name: "../escape", readOnly: true},
		{name: "test", readOnly: true, keys: k}, {name: "test", readOnly: true, migration: "trial"},
		{name: "test", keys: k, installer: "clean"}, {name: "test", keys: k, migration: "trial"},
		{name: "test", keys: trial, migration: "trial", installer: "clean"}, {name: "test", keys: clean},
	} {
		if bad.valid() {
			t.Fatal("accepted ambiguous inputs")
		}
	}
}

func TestPreviewHasNoPayload(t *testing.T) {
	dir := t.TempDir()
	o := options{name: "view", readOnly: true}
	code, err := o.materialize(t.Context(), dir)
	if err != nil || !strings.Contains(code, "winsetup.Preview(") || strings.Contains(code, "winsetup.Run(") || strings.Contains(code, "//go:embed") {
		t.Fatal("incorrect preview", err)
	}
	if entries, e := os.ReadDir(dir); e != nil || len(entries) != 0 {
		t.Fatal("copied payload")
	}
	if err := checkLauncher(filepath.Join(dir, "missing"), "asInvoker"); err == nil {
		t.Fatal("accepted missing launcher")
	}
}

func TestUnsignedKitCannotBeEmbedded(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "BUILD.txt"), []byte("marker"), 0600); err != nil {
		t.Fatal(err)
	}
	o := options{name: "install", installer: dir, keys: winsetup.Keys{Setup: strings.Repeat("aa", 32), Installer: strings.Repeat("ab", 32)}}
	if !o.valid() {
		t.Fatal("invalid fixture")
	}
	if src, err := o.materialize(t.Context(), t.TempDir()); err == nil || src != "" {
		t.Fatal("unsigned input reached compiler")
	}
}
