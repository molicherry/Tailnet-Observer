package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	up "github.com/molicherry/Tailnet-Observer/internal/linuxupdate"
)

func manifest(t *testing.T, tag string) string {
	t.Helper()
	var b bytes.Buffer
	for _, name := range up.Members() {
		data := name
		if !strings.HasPrefix(name, "systemd/") {
			data += tag
		}
		fmt.Fprintf(&b, "%s  %s\n", up.SHA([]byte(data)), name)
	}
	path := filepath.Join(t.TempDir(), up.Manifest)
	if err := os.WriteFile(path, b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestUnsignedApprovalOnly(t *testing.T) {
	old, next := manifest(t, "before"), manifest(t, "next")
	now := time.Unix(1780000000, 0)
	out := filepath.Join(t.TempDir(), up.Document)
	if err := prepare(t.Context(), old, next, up.Legacy, 3, now, now.Add(time.Hour), out); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(out)
	var a up.Approval
	if err != nil || json.Unmarshal(raw, &a) != nil || a.Version != buildversion.Current || a.Sequence != 3 || a.FromCore != up.Legacy || a.ToCore != up.Current {
		t.Fatal("malformed request")
	}
	if _, e := os.Lstat(out + ".sig"); !os.IsNotExist(e) {
		t.Fatal("unexpected signing")
	}
	if prepare(t.Context(), old, next, up.Legacy, 4, now, now.Add(time.Hour), out) == nil {
		t.Fatal("overwrote request")
	}
	if b, e := os.ReadFile(out); e != nil || !bytes.Equal(b, raw) {
		t.Fatal("changed previous request")
	}

	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	bad := filepath.Join(t.TempDir(), "unused")
	for _, x := range []struct {
		ctx       context.Context
		src, core string
		seq       uint64
		valid     time.Duration
	}{
		{stopped, old, up.Legacy, 1, time.Hour}, {t.Context(), old, up.Current, 1, 31 * 24 * time.Hour}, {t.Context(), old, up.Legacy, 0, time.Hour},
		{t.Context(), next, up.Current, 2, time.Hour}, {t.Context(), old, "0.0.0", 2, time.Hour}, {t.Context(), out, up.Legacy, 1, time.Hour},
	} {
		if prepare(x.ctx, x.src, next, x.core, x.seq, now, now.Add(x.valid), bad) == nil {
			t.Fatal("invalid source, order or date accepted")
		}
		if _, e := os.Lstat(bad); !os.IsNotExist(e) {
			t.Fatal("left a request on refusal")
		}
	}
}
