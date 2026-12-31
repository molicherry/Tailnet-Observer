//go:build integration && busybox_field

package main

import (
	"archive/zip"
	"errors"
	"net"
	"os"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/busyboxfull"
)

func TestBusyBoxStaleSocketFence(t *testing.T) {
	bbRequireLab(t)
	dir := t.TempDir()
	if os.Chmod(dir, 0700) != nil {
		t.Fatal("bad socket lab")
	}
	path := dir + "/core.sock"
	listener, e := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if e != nil {
		t.Fatal(e)
	}
	listener.SetUnlinkOnClose(false)
	inv := strings.Repeat("b", 32)
	record, e := bbSocketStamp(path, demoRun, inv)
	if e != nil || bbAtomicWrite(dir+"/socket", record) != nil {
		t.Fatal("socket metadata")
	}
	if bbQuarantine(t.Context(), path, dir, demoRun, inv) == nil || bbMissing(path) {
		t.Fatal("moved a live socket")
	}
	if e = listener.Close(); e != nil {
		t.Fatal(e)
	}
	if bbQuarantine(t.Context(), path, dir, demoRun, demoRun) == nil {
		t.Fatal("wrong invocation accepted")
	}
	if e = bbQuarantine(t.Context(), path, dir, demoRun, inv); e != nil || !bbMissing(path) || bbMissing(dir+"/stale-"+inv) {
		t.Fatal("stale socket blocked restart", e)
	}
	if e = os.WriteFile(path, []byte("do not touch"), 0600); e != nil {
		t.Fatal(e)
	}
	if bbQuarantine(t.Context(), path, dir, demoRun, inv) == nil || bbMissing(path) {
		t.Fatal("moved unrelated file")
	}
}

func TestBusyBoxOfflineInstallAndTampering(t *testing.T) {
	bbRequireLab(t)
	root := t.TempDir()
	if os.Chmod(root, 0700) != nil {
		t.Fatal("private stage")
	}
	inst := bbInstall{stage: root, kitStage: root + "/staged", kit: root + "/kit"}
	raw, e := os.Create(root + "/" + busyboxfull.Archive)
	if e != nil {
		t.Fatal(e)
	}
	z := zip.NewWriter(raw)
	var manifest strings.Builder
	for _, name := range busyboxfull.Files() {
		w, e := z.Create(name)
		if e != nil {
			t.Fatal(e)
		}
		data := []byte("synthetic " + name)
		if _, e = w.Write(data); e != nil {
			t.Fatal(e)
		}
		manifest.WriteString(hash(data) + "  " + name + "\n")
	}
	w, e := z.Create(busyboxfull.Manifest)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = w.Write([]byte(manifest.String())); e != nil {
		t.Fatal(e)
	}
	if e = errors.Join(z.Close(), raw.Close()); e != nil {
		t.Fatal(e)
	}
	inst.pin = hash([]byte("invalid"))
	if inst.installCore(t.Context()) == nil || !bbMissing(inst.kitStage) {
		t.Fatal("published unpinned data")
	}
	inst.pin = hash([]byte(manifest.String()))
	if e = inst.installCore(t.Context()); e != nil {
		t.Fatal(e)
	}
	if e = bbCopy(t.Context(), inst.kit+"/bin/observer-agent-full", root+"/agent", 0755); e != nil {
		t.Fatal(e)
	}
	if e = bbCheckKit(t.Context(), inst.kit, root+"/agent", inst.pin); e != nil {
		t.Fatal(e)
	}
	if inst.installCore(t.Context()) == nil {
		t.Fatal("overwrote existing kit")
	}
	if e = os.WriteFile(root+"/agent", []byte("changed"), 0755); e != nil {
		t.Fatal(e)
	}
	if bbCheckKit(t.Context(), inst.kit, root+"/agent", inst.pin) == nil {
		t.Fatal("unverified writer")
	}
	if e = os.Chmod(inst.kit+"/bin/tailscale", 0777); e != nil {
		t.Fatal(e)
	}
	if bbVerifyTree(t.Context(), inst.kit, inst.pin) == nil {
		t.Fatal("accepted unsafe kit")
	}
}

func TestBusyBoxPreservationGuardAndCommit(t *testing.T) {
	bbRequireLab(t)
	f := newBBLab(t)
	f.base.Version = "1.106.6"
	f.base.Daemon = hash([]byte("trusted daemon"))
	f.base.Identity.Addresses = hash([]byte("two kernel addresses"))
	f.base.Identity.Device = hash([]byte("device"))
	f.live = f.base.Identity
	var cur transaction
	if e := execute(t.Context(), f, &cur, command{action: "begin", preserve: true}); e != nil || cur.Phase != awaitingIdentity {
		t.Fatal("same-node trial", e)
	}
	if e := execute(t.Context(), f, &cur, command{action: "verify", id: cur.ID, sameNode: true}); e != nil {
		t.Fatal(e)
	}
	if e := execute(t.Context(), f, &cur, command{action: "confirm", id: cur.ID}); e != nil {
		t.Fatal(e)
	}
	rec, e := f.j.load()
	if e != nil || rec.Phase != committed || !rec.preserves() || !bbMatch(rec, f.live) {
		t.Fatal("lost original proof")
	}
	wrong := f.live
	wrong.Addresses = hash([]byte("different"))
	if bbMatch(rec, wrong) {
		t.Fatal("lost kernel address check")
	}
	if e = f.command(t.Context(), "rollback"); e != nil {
		t.Fatal(e)
	}
}
