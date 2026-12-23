package main

import (
	"bytes"
	"context"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/test/testutil"
)

func TestReceiverPairedWindows(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(testutil.TempDir(t), "primary")
	p := pairedService(t, "")
	if checkLiteDir(dir, true) != nil || saveCheckedLite(ctx, dir, p) != nil {
		t.Fatal("first pair")
	}
	before, err := loadReceiver(ctx, dir)
	if err != nil || !before.paired() {
		t.Fatal("paired reader absent", err)
	}
	lock, err := lockReceiverChange(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if lock.Close() != nil {
			t.Error("unlock")
		}
	}()
	s := receiverSelection{Active: receiverRef{Slot: originalSlot, ID: before.fingerprint()}}
	if saveReceiverState(ctx, dir, s) != nil {
		t.Fatal("initial selection")
	}
	if before.canMoveTo(receiverProfile{writer: testWriter(t)}) {
		t.Fatal("reader lost")
	}
	req, finish, err := servicePairing.start(p.src, "")
	if err != nil {
		t.Fatal(err)
	}
	resp, remote, err := servicePairing.accept(req, liveNode{"replacement", "tn", netip.MustParseAddr("100.64.0.5")})
	if err != nil {
		t.Fatal(err)
	}
	newPair, err := finishServicePair(resp+" "+serviceProof(remote, "server"), finish)
	if err != nil || newPair != remote {
		t.Fatal("synthetic pairing")
	}
	next := receiverProfile{writer: newPair.credential("writer"), reader: newPair.credential("reader")}
	s.Pending = receiverRef{Slot: strings.Repeat("b", 64), ID: next.fingerprint()}
	pairedDir := s.Pending.path(dir)
	if checkLiteDir(pairedDir, true) != nil || saveCheckedLite(ctx, pairedDir, newPair) != nil || saveReceiverState(ctx, dir, s) != nil {
		t.Fatal("safe staging")
	}
	if err := changeReceiver(ctx, dir, s, false, func(context.Context, receiverProfile) error { return errRoster }); err == nil {
		t.Fatal("reader proof omitted")
	}
	if old, err := receiverState(ctx, dir); err != nil || old != s {
		t.Fatal("reader change committed despite failed proof")
	}
	if err := changeReceiver(ctx, dir, s, false, func(_ context.Context, p receiverProfile) error {
		if !p.paired() || p != next {
			t.Fatal("stale role passed into new selection")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"lite-check", "lite-run"} {
		root, unlock, e := clientRoot(ctx, dir, command == "lite-run")
		if e != nil || root != pairedDir || checkLite(ctx, root) != nil || unlock() != nil {
			t.Fatal("active paired root", e)
		}
	}
	if old, e := loadReceiver(ctx, dir); e != nil || old != before {
		t.Fatal("original reader replaced")
	}
	payload, err := readPrivate(ctx, filepath.Join(dir, receiverDir, receiverFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, val := range []string{p.writer, p.reader, newPair.writer, newPair.reader, next.fingerprint(), s.Pending.Slot, newPair.ns.ServerNodeID} {
		if bytes.Contains(payload, []byte(val)) {
			t.Fatal("unencrypted selection")
		}
	}
	if _, err := protectReceiver(payload, dir, false); err == nil {
		t.Fatal("selection unsealed outside its directory")
	}
}
