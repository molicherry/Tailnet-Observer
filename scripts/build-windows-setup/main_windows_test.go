//go:build windows && amd64

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/clientupdate"
	"github.com/molicherry/Tailnet-Observer/internal/winsetup"
)

func TestWindowsUpdateBuildRequiresSeparateTrust(t *testing.T) {
	k := winsetup.Keys{Setup: strings.Repeat("12", 32), Installer: strings.Repeat("ab", 32), Migration: strings.Repeat("bc", 32)}
	ch := "preview"
	if strings.Contains(buildversion.Current, "-beta.") {
		ch = "beta"
	} else if strings.HasPrefix(buildversion.Current, "v") {
		ch = "stable"
	}
	channel := clientupdate.Trust{Root: "https://updates.example.invalid/windows/", Channel: ch, FeedKey: strings.Repeat("cd", 32), SetupKey: k.Setup}
	o := options{name: "test", installer: "new", migration: "trial", keys: k, updates: channel}
	if !o.valid() {
		t.Fatal("complete channel rejected")
	}
	for _, key := range []string{"", k.Setup, k.Installer, k.Migration} {
		bad := o
		bad.updates.FeedKey = key
		if bad.valid() {
			t.Fatal("missing or shared key accepted")
		}
	}
	for _, bad := range []options{
		{name: "only-setup", signed: "dir", keys: winsetup.Keys{Setup: k.Setup}, updates: channel},
		{name: "only-msi", installer: "new", keys: winsetup.Keys{Setup: k.Setup, Installer: k.Installer}, updates: channel},
		{name: "incomplete", installer: "new", migration: "trial", keys: k, updates: clientupdate.Trust{Root: channel.Root}},
		{name: "read", readOnly: true, updates: channel},
	} {
		if bad.valid() {
			t.Fatal("incomplete build accepted")
		}
	}
}

func TestLauncherInputs(t *testing.T) {
	k := winsetup.Keys{Setup: strings.Repeat("12", 32), Installer: strings.Repeat("ab", 32), Migration: strings.Repeat("bc", 32)}
	clean, trial := k, k
	clean.Migration = ""
	trial.Installer = ""
	outer := winsetup.Keys{Setup: k.Setup}
	for _, good := range []options{
		{name: "release", signed: "signed-launcher", keys: outer},
		{name: "test", readOnly: true},
		{name: "dual", keys: k, installer: "clean", migration: "trial"},
		{name: "prior", keys: k, installer: "clean", migration: "trial", previous: "previous"},
		{name: "both", keys: k, installer: "clean", migration: "trial", previous: "previous", stable: "stable"},
		{name: "existing-1", keys: trial, migration: "trial"},
		{name: "new_2", keys: clean, installer: "clean"},
	} {
		if !good.valid() {
			t.Fatal("valid inputs rejected")
		}
	}
	for _, bad := range []options{
		{name: "test", signed: "dir", keys: k},
		{name: "test", signed: "dir", keys: outer, installer: "stage"},
		{name: "test", signed: "dir", keys: outer, migration: "existing"},
		{name: "test", signed: "dir", keys: outer, previous: "old"},
		{name: "test", signed: "dir", keys: outer, stable: "old"},
		{name: "test", readOnly: true, stable: "old"},
		{name: "test", keys: clean, installer: "clean", stable: "old"},
		{name: "test", signed: "dir", keys: outer, readOnly: true},
		{name: "test", signed: "dir", keys: winsetup.Keys{Setup: strings.Repeat("0", 64)}},
		{name: "test", signed: "dir"},
		{}, {name: "..", readOnly: true}, {name: "con", readOnly: true}, {name: "../escape", readOnly: true},
		{name: "test", readOnly: true, keys: k}, {name: "test", readOnly: true, migration: "trial"},
		{name: "test", readOnly: true, previous: "previous"},
		{name: "test", keys: clean, installer: "clean", previous: "previous"},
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
	pack := options{name: "release", signed: dir, keys: winsetup.Keys{Setup: o.keys.Setup}}
	if !pack.valid() || pack.pack(t.Context(), filepath.Join(t.TempDir(), "out")) == nil {
		t.Fatal("unsigned setup repackaged")
	}
	if src, err := pack.materialize(t.Context(), t.TempDir()); err == nil || src != "" {
		t.Fatal("pack mode should never call the compiler")
	}
}
