package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/molicherry/Tailnet-Observer/test/testutil"
)

func TestLiteDPAPIAndWriterLock(t *testing.T) {
	parent := testutil.TempDir(t)
	root := filepath.Join(parent, "new profile")
	if err := checkLiteDir(root, false); err == nil {
		t.Fatal("missing directory accepted")
	}
	if err := checkLiteDir(root, true); err != nil {
		t.Fatal(err)
	}
	lock, err := lockLite(root)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := lockLite(root); err == nil {
		if second.Close() != nil {
			t.Fatal("second lock close failed")
		}
		t.Fatal("two writers admitted")
	}
	if lock.Close() != nil {
		t.Fatal("cannot release profile")
	}
	lock, err = lockLite(root)
	if err != nil || lock.Close() != nil {
		t.Fatal("cannot reacquire profile")
	}

	const domain = "server.example.test"
	p := pairedService(t, domain)
	ctx := t.Context()
	if err := saveCredentials(ctx, root, p); err != nil {
		t.Fatal(err)
	}
	if err := checkLite(ctx, root); err != nil {
		t.Fatal(err)
	}
	if err := saveCredentials(ctx, root, pairedService(t, domain)); err == nil {
		t.Fatal("overwrote profile")
	}
	for _, role := range []string{"writer", "reader"} {
		got, err := loadCredential(ctx, root, role)
		if err != nil || got != p.credential(role) {
			t.Fatal("DPAPI role round trip failed")
		}
	}
	path := filepath.Join(root, "profile.dpapi")
	payload, err := readPrivate(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{domain, p.reader, p.writer, p.agentID, p.ns.InstanceID} {
		if bytes.Contains(payload, []byte(raw)) {
			t.Fatal("unencrypted profile content")
		}
	}
	var saved protectedCredentials
	if err := json.Unmarshal(payload, &saved); err != nil {
		t.Fatal(err)
	}
	if _, err := dpapi(saved.Writer, root, "reader", false); err == nil {
		t.Fatal("cross-role decryption succeeded")
	}
	if _, err := dpapi(saved.Reader, filepath.Join(parent, "other"), "reader", false); err == nil {
		t.Fatal("profile moved to another directory")
	}
	saved.Reader[0] ^= 1
	changed, err := json.Marshal(saved)
	if err != nil || os.WriteFile(path, changed, 0600) != nil {
		t.Fatal("cannot prepare invalid profile")
	}
	if err := checkLite(ctx, root); err == nil {
		t.Fatal("damaged reader accepted")
	}
	if _, err := loadCredential(ctx, root, "writer"); err != nil {
		t.Fatal("writer requires reader access")
	}
}
