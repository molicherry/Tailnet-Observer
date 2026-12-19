package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func newWinVault(t *testing.T) winVault {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	d := winVault{filepath.Join(t.TempDir(), "isolated"), winAccess{user.User.Sid}}
	if err := d.access.directory(t.Context(), d.dir, true); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestWinEnvelopeFormats(t *testing.T) {
	for data, want := range map[string]string{
		`{"_machinekey":"opaque","profile":"other"}`:                                           "file",
		`{"data":"opaque","nonce":"nonce","key":{"Public":"a","Private":"b"}}`:                 "tpm",
		`{"key":{"Private":"b","Public":"a"},"nonce":"nonce","data":"opaque","extra":"other"}`: "",
		`{"_machinekey":"x","nonce":"y"}`:                                                      "", `{"_machinekey":""}`: "", `{"_machinekey":"x","_machinekey":"y"}`: "",
		`{"data":"opaque","nonce":"nonce","key":{"Public":"a","Public":"b"}}`: "",
		`{"nonce":"nonce","key":{},"data":"x"}`:                               "", `{"_machinekey":"a"}true`: "", `{"_machinekey":"x","public":1}`: "",
		`{"key":{"Private":"p","Public":"u"},"data":"d","nonce":null}`: "", `[]`: "", `null`: "", `{}`: "",
	} {
		if got := windowsFormat([]byte(data)); got != want {
			t.Errorf("shape %q: %q, expected %q", data, got, want)
		}
	}
}

func TestWinRecoveryAccess(t *testing.T) {
	a, err := adminAccess()
	if err != nil {
		t.Fatal(err)
	}
	for _, directory := range []bool{true, false} {
		sa, e := a.attributes(directory)
		if e != nil || !a.allows(sa.SecurityDescriptor, directory) || a.allows(sa.SecurityDescriptor, !directory) {
			t.Fatal("wrong intended ACL", e)
		}
	}
	for _, s := range []string{
		"O:BAD:P(A;;FA;;;SY)(A;;FA;;;WD)",
		"O:BAD:(A;;FA;;;SY)(A;;FA;;;BA)",
		"O:WDD:P(A;;FA;;;SY)(A;;FA;;;BA)",
		"O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FR;;;WD)",
		"O:BAD:P(A;;FA;;;BA)(A;;FA;;;BA)",
		"O:BAD:P(D;;FA;;;SY)(A;;FA;;;BA)",
		"O:BAD:P(A;;FR;;;SY)(A;;FA;;;BA)",
	} {
		sd, err := windows.SecurityDescriptorFromString(s)
		if err != nil || a.allows(sd, false) {
			t.Error("untrusted ACL", err)
		}
	}
}

func TestWinRecoveryVault(t *testing.T) {
	d := newWinVault(t)
	ctx := t.Context()
	if _, err := d.load(); err != nil {
		t.Fatal(err)
	}
	f, err := d.lock(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Go(func() {
			other, e := d.lock(ctx)
			if e == nil {
				if err := other.Close(); err != nil {
					t.Error(err)
				}
			}
			if !errors.Is(e, errExclusive) {
				t.Errorf("shared writer: %v", e)
			}
		})
	}
	wg.Wait()
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	data := []byte(`{"_machinekey":"synthetic-opaque-snapshot"}`)
	name := winBackupName(demoRun, false)
	if err := d.sealed(name, data, false); err != nil {
		t.Fatal(err)
	}
	raw, err := d.read(name, 4096)
	if err != nil || bytes.Contains(raw, []byte("synthetic-opaque")) {
		t.Fatal("backup not protected", err)
	}
	if d.sealed(name, []byte("overwrite"), false) == nil || d.sealed(name, data, true) == nil {
		t.Fatal("overwrote backup")
	}
	other := winBackupName(demoRun, true)
	if err := d.write(other, raw, false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.unseal(other, 4096); err == nil {
		t.Fatal("swapped snapshots")
	}
	if d.write("../outside", data, false) == nil || d.write(`C:\outside`, data, false) == nil || d.write("file:ads", data, false) == nil {
		t.Fatal("unsafe name")
	}
	if err := os.Link(filepath.Join(d.dir, name), filepath.Join(d.dir, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := d.read(name, 4096); err == nil {
		t.Fatal("multiple links")
	}
	if err := os.WriteFile(filepath.Join(d.dir, "public"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.read("public", 4096); err == nil {
		t.Fatal("inherited permissions substituted for protected ACL")
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := d.lock(c); err == nil {
		t.Fatal("cancelled lock")
	}
}

func TestWinBootAndRecoveryPulse(t *testing.T) {
	now, err := (nativeWindows{}).clock()
	next, e := (nativeWindows{}).clock()
	if err != nil || e != nil || !now.live(next) {
		t.Fatal("unable to identify same boot", err, e)
	}
	first := winPulse{Instance: demoRun, Nonce: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Time: now}
	if !first.fresh(demoRun, "", next) || first.fresh(demoRun, first.Nonce, next) || first.fresh(first.Nonce, "", next) {
		t.Fatal("replay accepted")
	}
	next.UTC += 11
	if first.fresh(demoRun, "", next) {
		t.Fatal("stale wall time")
	}
	next = now
	next.Uptime += time.Minute
	if first.fresh(demoRun, "", next) {
		t.Fatal("stale monotonic time")
	}
	next = now
	next.Boot = hash([]byte("different boot"))
	if first.fresh(demoRun, "", next) {
		t.Fatal("pulse across boots")
	}
}
