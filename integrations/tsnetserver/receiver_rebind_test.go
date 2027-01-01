//go:build linux || windows

package main

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/test/testutil"
	"tailscale.com/feature/buildfeatures"
)

func testDestination(t *testing.T, id string, full bool) liteCredential {
	t.Helper()
	target, err := parseJoin([]string{"100.64.0.1", id, "tn"})
	if err != nil {
		t.Fatal(err)
	}
	target.full = full
	c, err := newWriter(target, liveNode{id: "second", tailnet: "tn", ip: netip.MustParseAddr("100.64.0.4")})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestReceiverMoveGuards(t *testing.T) {
	parent := filepath.Join(testutil.TempDir(t), "client")
	if !publicClientRoot(parent) || publicClientRoot("relative") {
		t.Fatal("invalid public profile root")
	}
	for _, path := range []string{
		filepath.Join(parent, receiverDir),
		filepath.Join(parent, strings.ToUpper(receiverDir), strings.Repeat("c", 64)),
		filepath.Join(parent, receiverDir, strings.Repeat("d", 64), "inner"),
	} {
		if publicClientRoot(path) || !errors.Is(joinWriter(t.Context(), path, nil, false), errProfile) {
			t.Fatal("user command accepted an internal profile")
		}
	}
	before := receiverProfile{writer: testDestination(t, "old", false)}
	after := receiverProfile{writer: testWriter(t)}
	if !before.canMoveTo(after) || before.canMoveTo(before) || before.canMoveTo(receiverProfile{writer: testDestination(t, "srv", true)}) {
		t.Fatal("invalid receiver transition")
	}
	for _, change := range []func(*receiverProfile){
		func(p *receiverProfile) { p.writer.Namespace.TailnetID = "new" },
		func(p *receiverProfile) { p.writer.Namespace.LocalNodeID = "new" },
		func(p *receiverProfile) { p.writer.Token = before.writer.Token },
		func(p *receiverProfile) { p.writer.Namespace.ServerNodeID = "old" },
		func(p *receiverProfile) { p.reader.Role = "reader" },
	} {
		invalid := after
		change(&invalid)
		if before.canMoveTo(invalid) {
			t.Fatal("unrelated receiver accepted")
		}
	}
	before.writer.Namespace.Channel = protocol.TransportModeSchemeCPublicDomainHTTPS
	if before.canMoveTo(after) {
		t.Fatal("implicit TLS downgrade")
	}
	ref := receiverRef{Slot: strings.Repeat("a", 64), ID: after.fingerprint()}
	s := receiverSelection{Active: receiverRef{Slot: originalSlot, ID: before.fingerprint()}, Pending: ref}
	if !s.valid() {
		t.Fatal("valid selector rejected")
	}
	for _, bad := range []receiverRef{{Slot: "../absolute", ID: ref.ID}, {Slot: originalSlot, ID: ref.ID}, {Slot: ref.Slot, ID: s.Active.ID}, {Slot: ref.Slot}} {
		broken := s
		broken.Pending = bad
		if broken.valid() {
			t.Fatal("invalid slot accepted")
		}
	}
	if _, err := s.next(true); err == nil {
		t.Fatal("rollback discarded a pending request")
	}
}

func TestReceiverRebindAndRollback(t *testing.T) {
	root := filepath.Join(testutil.TempDir(t), "profile")
	if runtime.GOOS == "linux" && (os.Geteuid() == 0 || os.Geteuid() == 65534) {
		if checkLiteDir(root, true) == nil {
			t.Fatal("privileged or shared profile allowed")
		}
		return
	}
	ctx := t.Context()
	old := testDestination(t, "old", false)
	newC := testWriter(t)
	if checkLiteDir(root, true) != nil || saveWriter(ctx, root, old) != nil {
		t.Fatal("private original")
	}
	for _, args := range [][]string{{"stage"}, {"stage", "invalid", "new", "tn"}, {"pair"}, {"pair", "--invalid"}} {
		// A syntactically valid Windows Lite pair reaches the build gate
		// before the code is allowed to inspect the existing writer role.
		want := errRebindUsage.Error()
		if len(args) == 1 && args[0] == "pair" && runtime.GOOS == "windows" && !windowsFullBuild && buildfeatures.HasLogTail {
			want = "rebuild with -tags=ts_omit_logtail"
		}
		if err := receiverCommand(ctx, root, args, false); err == nil || err.Error() != want {
			t.Fatalf("expected %q, got %v", want, err)
		}
		if _, err := os.Lstat(filepath.Join(root, receiverDir)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("invalid arguments altered a legacy directory")
		}
	}
	queue := filepath.Join(root, "pending.sqlite")
	if err := os.WriteFile(queue, []byte("old queue only"), 0600); err != nil {
		t.Fatal(err)
	}
	lock, err := lockReceiverChange(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if lock.Close() != nil {
			t.Error("change lock")
		}
	}()
	if _, err := lockReceiverChange(root); err == nil {
		t.Fatal("concurrent changes allowed")
	}
	s := receiverSelection{Active: receiverRef{Slot: originalSlot, ID: (receiverProfile{writer: old}).fingerprint()}}
	if err := saveReceiverState(ctx, root, s); err != nil {
		t.Fatal(err)
	}
	s.Pending = receiverRef{Slot: strings.Repeat("f", 64), ID: (receiverProfile{writer: newC}).fingerprint()}
	candidate := s.Pending.path(root)
	if checkLiteDir(candidate, true) != nil || saveWriter(ctx, candidate, newC) != nil || saveReceiverState(ctx, root, s) != nil {
		t.Fatal("stage")
	}
	verify := func(selected string, running bool) func() error {
		t.Helper()
		path, release, err := clientRoot(ctx, root, running)
		if err != nil || path != selected {
			t.Fatal("wrong receiver", err)
		}
		b, err := os.ReadFile(queue)
		if err != nil || string(b) != "old queue only" {
			t.Fatal("old queue changed")
		}
		if _, err := os.Lstat(filepath.Join(candidate, "pending.sqlite")); !os.IsNotExist(err) {
			t.Fatal("candidate inherited old data")
		}
		return release
	}
	if verify(root, false)() != nil {
		t.Fatal("close")
	}
	held, err := lockLite(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := changeReceiver(ctx, root, s, false, nil); !errors.Is(err, errReceiverBusy) {
		t.Fatal("running writer was replaced")
	}
	if held.Close() != nil {
		t.Fatal("close lock")
	}
	for _, failure := range []error{errPendingReceiver, errDenied, errIdentity, errJoin, context.DeadlineExceeded} {
		err := changeReceiver(ctx, root, s, false, func(_ context.Context, p receiverProfile) error {
			if p.writer != newC {
				t.Fatal("previous credential used")
			}
			return failure
		})
		if !errors.Is(err, failure) || verify(root, false)() != nil {
			t.Fatal("failed change committed", err)
		}
	}
	stopped, stop := context.WithCancel(ctx)
	if err := changeReceiver(stopped, root, s, false, func(context.Context, receiverProfile) error { stop(); return nil }); err == nil || verify(root, false)() != nil {
		t.Fatal("cancellation committed")
	}
	stop()
	lab := newCollectorTestServer(t)
	policy := withProof(lab.base, newC)
	if state, e := requestCollector(ctx, policy, newC); e != nil || state != "pending" {
		t.Fatal(state, e)
	}
	confirm := func(ctx context.Context, p receiverProfile) error { return confirmReceiver(ctx, policy, p.writer) }
	if err := changeReceiver(ctx, root, s, false, confirm); err == nil || verify(root, false)() != nil {
		t.Fatal("unapproved switch")
	}
	if err := lab.cfg.Collectors.Decide(ctx, newC.AgentID, "approve", time.Now()); err != nil {
		t.Fatal(err)
	}
	lab.lies.Store(true)
	before := lab.auth.Load()
	if err := changeReceiver(ctx, root, s, false, confirm); err == nil || lab.auth.Load() != before {
		t.Fatal("unverified peer received credential")
	}
	lab.lies.Store(false)
	if err := changeReceiver(ctx, root, s, false, confirm); err != nil {
		t.Fatal("activation", err)
	}
	roster, err := readRoster(ctx, lab.base, lab.reader)
	if err != nil || len(roster.Sources) != 2 || !roster.Sources[1].Registered || roster.Sources[1].SampledAt != nil {
		t.Fatal("registration was not isolated", err)
	}
	if originalReceiver(ctx, root) == nil {
		t.Fatal("stale original writer resumed")
	}
	current, err := receiverState(ctx, root)
	if err != nil || current.Active != s.Pending || current.Previous != s.Active || current.Pending.valid() {
		t.Fatal("selection did not survive reload")
	}
	release := verify(candidate, true)
	if err := changeReceiver(ctx, root, current, true, nil); !errors.Is(err, errReceiverBusy) {
		t.Fatal("concurrent rollback", err)
	}
	if release() != nil {
		t.Fatal("release lock")
	}
	if err := changeReceiver(ctx, root, current, true, func(context.Context, receiverProfile) error { return errIdentity }); err == nil || verify(candidate, false)() != nil {
		t.Fatal("unsafe rollback")
	}
	if err := changeReceiver(ctx, root, current, true, func(_ context.Context, p receiverProfile) error {
		if p.writer != old {
			t.Fatal("wrong rollback grant")
		}
		return nil
	}); err != nil || verify(root, false)() != nil {
		t.Fatal("rollback", err)
	}
	if err := changeReceiver(ctx, root, current, true, nil); err == nil {
		t.Fatal("stale change accepted")
	}
	path := filepath.Join(root, receiverDir, receiverFile)
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := clientRoot(ctx, root, true); err == nil {
		t.Fatal("invalid selector reused old queue")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := clientRoot(ctx, root, true); err == nil {
		t.Fatal("missing selector reused old queue")
	}
}

func TestReceiverRosterWithoutPairedWriter(t *testing.T) {
	c := testWriter(t)
	c.AgentID, c.Namespace.InstanceID = "paired", "original"
	c.Role = "reader"
	newWriter := testWriter(t)
	next := server.CollectorSummary{AgentID: newWriter.AgentID, InstanceID: newWriter.Namespace.InstanceID,
		NodeID: c.Namespace.LocalNodeID, Mode: protocol.AgentModeLite}
	r := server.CollectorRoster{ServerTime: time.Now(), Sources: []server.CollectorSummary{}}
	if !validRoster(r, c) {
		t.Fatal("empty authorized list rejected")
	}
	r.Sources = []server.CollectorSummary{next}
	if !validRoster(r, c) {
		t.Fatal("replacement on original device rejected")
	}
	for _, mutate := range []func(*server.CollectorSummary){
		func(s *server.CollectorSummary) { s.Primary = true },
		func(s *server.CollectorSummary) { s.AgentID = c.AgentID },
		func(s *server.CollectorSummary) { s.AgentID = "unknown-legacy" },
		func(s *server.CollectorSummary) {
			s.AgentID, s.InstanceID, s.NodeID = c.AgentID, c.Namespace.InstanceID, "wrong"
		},
	} {
		r.Sources[0] = next
		mutate(&r.Sources[0])
		if validRoster(r, c) {
			t.Fatal("accepted an unbound legacy source")
		}
	}
	r.Sources = nil
	if validRoster(r, c) {
		t.Fatal("missing sources accepted as an empty list")
	}
}

func TestReceiverHostRoster(t *testing.T) {
	c := testWriter(t)
	ns := c.Namespace
	p := server.CollectorSummary{Primary: true, AgentID: c.AgentID, InstanceID: ns.InstanceID, NodeID: ns.LocalNodeID}
	host := server.CollectorSummary{Local: true, AgentID: testWriter(t).AgentID, InstanceID: "host", NodeID: ns.ServerNodeID, Mode: protocol.AgentModeLite}
	r := server.CollectorRoster{ServerTime: time.Now(), Sources: []server.CollectorSummary{p, host}}
	if !validRoster(r, c) {
		t.Fatal("local writer missing")
	}
	for _, edit := range []func(*server.CollectorSummary){
		func(s *server.CollectorSummary) { s.Primary = true }, func(s *server.CollectorSummary) { s.Local = false }, func(s *server.CollectorSummary) { s.NodeID = "other" }, func(s *server.CollectorSummary) { s.Mode = protocol.AgentModeEmbedded },
	} {
		s := host
		edit(&s)
		r.Sources[1] = s
		if validRoster(r, c) {
			t.Fatal("forged host accepted")
		}
	}
	other := host
	other.AgentID = testDestination(t, "srv", true).AgentID
	other.Mode = protocol.AgentModeFull
	r.Sources = []server.CollectorSummary{p, host, other}
	if validRoster(r, c) {
		t.Fatal("two host grants accepted")
	}
	if !validPurpose(ns, "other", "business") || validPurpose(ns, "other", "mixed") || validPurpose(ns, ns.ServerNodeID, "business") || !validPurpose(ns, ns.ServerNodeID, "monitoring") {
		t.Fatal("external purpose")
	}
	ns.LocalNodeID = ns.ServerNodeID
	if validPurpose(ns, "other", "business") || validPurpose(ns, "other", "monitoring") || !validPurpose(ns, "other", "mixed") {
		t.Fatal("host purpose")
	}
}
