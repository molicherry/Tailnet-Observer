package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestHistoryBackupStrictID(t *testing.T) {
	id := historyID()
	if !validHistoryID(id) {
		t.Fatal("rejected generated ID")
	}
	for _, wrong := range []string{"", id[:16], "../" + id, id + "x", id[:17] + "abcdefghijklmnop", id[:17] + "0123456789ABCDEF",
		"20010101T000000Z/" + id[17:], "20010231T180000Z-" + id[17:], "20011002T000000Z-../history-check"} {
		if validHistoryID(wrong) {
			t.Errorf("accepted %q", wrong)
		}
	}
}

func TestHistoryBackupLocalCommand(t *testing.T) {
	ctx := t.Context()
	_, s := fixture()
	s.ServerIP = "100.64.0.1"
	root := writeConfig(t, s, "")
	call := func(args ...string) error { return historyBackupCommand(ctx, root, args) }
	for _, args := range [][]string{nil, {"create", "."}, {"verify"}, {"restore-copy", "../invalid"}, {"create", "../x"}, {"erase", historyID()}} {
		if call(args...) == nil {
			t.Fatal("accepted invalid command")
		}
	}
	if !serviceAccount() {
		if !errors.Is(call("create"), errProfile) {
			t.Fatal("backup must require the service account")
		}
		return
	}
	src := filepath.Join(root, historyFile)
	if call("create") == nil {
		t.Fatal("created missing source")
	}
	if _, err := os.Lstat(src); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("changed missing source")
	}
	store, err := storage.Open(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := store.Register(ctx, s.AgentID, s.Namespace.InstanceID, protocol.TailnetBinding{
		TailnetID: s.Namespace.TailnetID, NodeID: s.Namespace.LocalNodeID, ControlURL: "https://controlplane.tailscale.com",
	}); err != nil {
		t.Fatal(err)
	}
	if err := call("create"); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(root, historyImages))
	if err != nil || len(entries) != 1 || !validHistoryID(entries[0].Name()) {
		t.Fatal("incomplete publication", err)
	}
	id := entries[0].Name()
	image := filepath.Join(root, historyImages, id)
	for _, cmd := range []string{"verify", "restore-copy", "verify"} {
		if err := call(cmd, id); err != nil {
			t.Fatal(cmd, err)
		}
	}
	if call("restore-copy", id) == nil {
		t.Fatal("overwrote recovery")
	}
	m, err := readHistoryNote(image)
	copy, restoreErr := readHistoryNote(filepath.Join(root, historyCopies, id))
	if err != nil || restoreErr != nil || m != copy {
		t.Fatal("restore differs")
	}
	if err := writeSelection(ctx, root, modeSelection{active: modeStandalone, pending: modeHost}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(call("verify", id), errMode) {
		t.Fatal("ignored pending switch")
	}
	if err := writeSelection(ctx, root, modeSelection{active: modeStandalone}); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(image, filepath.Join(root, historyImages, historyIDForAlias(id))); err != nil {
		t.Fatal(err)
	}
	if call("verify", historyIDForAlias(id)) == nil {
		t.Fatal("symlink accepted")
	}
	note := filepath.Join(image, historyNote)
	alias := filepath.Join(root, "alias")
	if err := os.Link(note, alias); err != nil {
		t.Fatal(err)
	}
	if call("verify", id) == nil {
		t.Fatal("hardlinked manifest accepted")
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(note, 0644); err != nil {
		t.Fatal(err)
	}
	if call("verify", id) == nil {
		t.Fatal("readable manifest accepted")
	}
	if err := os.Chmod(note, 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(note, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(" "); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := call("verify", id); err == nil || strings.Contains(err.Error(), root) || strings.Contains(err.Error(), id) {
		t.Fatal("noncanonical note or unsanitized failure")
	}
}

func historyIDForAlias(id string) string {
	if id[32] == '0' {
		return id[:32] + "1"
	}
	return id[:32] + "0"
}

func TestHistoryPublishDoesNotReplaceOrFollow(t *testing.T) {
	if !serviceAccount() {
		return
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	id := historyID()
	protected := filepath.Join(root, id)
	err := publishHistory(t.Context(), root, id, func(path string) (storage.HistoryManifest, error) {
		if err := os.WriteFile(path, []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(protected, 0700); err != nil {
			t.Fatal(err)
		}
		return storage.HistoryManifest{Bytes: 4}, nil
	})
	if err == nil {
		t.Fatal("replaced output which appeared mid-write")
	}
	if entries, e := os.ReadDir(protected); e != nil || len(entries) != 0 {
		t.Fatal("output changed", e)
	}
	if entries, e := os.ReadDir(root); e != nil || len(entries) != 1 {
		t.Fatal("stage remained", e)
	}
}
