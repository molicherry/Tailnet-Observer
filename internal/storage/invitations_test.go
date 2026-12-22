package storage

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestInvitationConcurrentOneTimeAndIndependentApproval(t *testing.T) {
	ctx, now, ns := t.Context(), time.Now().UTC().Truncate(time.Second), collectorNS()
	path := filepath.Join(t.TempDir(), "grants.sqlite")
	handles := []*CollectorAccess{collectorDB(t, path), collectorDB(t, path)}
	s := handles[0]
	proof := sha256.Sum256([]byte("synthetic bootstrap"))
	id, err := s.InviteEmbedded(ctx, ns, "mobile", proof, now)
	if err != nil || !ingest.ValidInvitation(id) {
		t.Fatal(err)
	}
	for _, mode := range []protocol.AgentMode{protocol.AgentModeLite, protocol.AgentModeFull, protocol.AgentModeEmbedded} {
		if _, err := s.RequestMode(ctx, ns, "mobile", proof, now, mode); !errors.Is(err, ErrCollectorDenied) {
			t.Fatal("ticket became a writer", mode, err)
		}
	}
	type result struct {
		id     string
		digest [32]byte
		err    error
	}
	start, done := make(chan struct{}), make(chan result, 12)
	for i := 0; i < cap(done); i++ {
		go func() {
			m := sha256.Sum256([]byte(fmt.Sprintf("device %d", i)))
			<-start
			a, e := handles[i%2].RedeemEmbedded(ctx, ns, "mobile", proof, m, now)
			done <- result{a, m, e}
		}()
	}
	close(start)
	var winner result
	for range cap(done) {
		r := <-done
		if r.err == nil {
			if winner.id != "" || !ingest.EmbeddedCollector(r.id) {
				t.Fatal("ticket exchanged twice")
			}
			winner = r
		} else if !errors.Is(r.err, ErrCollectorDenied) || r.id != "" {
			t.Fatal(r.err)
		}
	}
	if winner.id == "" {
		t.Fatal("no identity created")
	}
	if err := s.CancelInvitation(ctx, id, now); !errors.Is(err, ErrCollectorDenied) {
		t.Fatal(err)
	}
	agent, binding := ingest.IdentityForMode(ns, "mobile", winner.digest, protocol.AgentModeEmbedded)
	if agent != winner.id {
		t.Fatal("wrong identity")
	}
	check := func(state string, allowed bool, want error) {
		t.Helper()
		got, err := s.EmbeddedState(ctx, ns, "mobile", id, winner.digest, now)
		if got != state || !errors.Is(err, want) {
			t.Fatalf("state %q err %v", got, err)
		}
		if err := s.Check(ctx, agent, binding.InstanceID, "mobile", winner.digest); (err == nil) != allowed || !allowed && !errors.Is(err, ErrCollectorDenied) {
			t.Fatal("write permission", err)
		}
	}
	check("pending", false, nil)
	if state, err := s.EmbeddedState(ctx, ns, "other", id, winner.digest, now); !errors.Is(err, ErrCollectorDenied) || state != "" {
		t.Fatal("cross-node receipt", err)
	}
	if _, err := s.InviteEmbedded(ctx, ns, "other", winner.digest, now); !errors.Is(err, ErrCollectorDenied) {
		t.Fatal("recycled writer as ticket", err)
	}
	if err := s.Decide(ctx, agent, "approve", now); err != nil {
		t.Fatal(err)
	}
	check("active", true, nil)
	if err := s.Decide(ctx, agent, "revoke", now); err != nil {
		t.Fatal(err)
	}
	check("", false, ErrCollectorDenied)
	if _, err := s.RedeemEmbedded(ctx, ns, "mobile", proof, winner.digest, now); !errors.Is(err, ErrCollectorDenied) {
		t.Fatal("resurrected", err)
	}
}

func TestInvitationExpiryCancellationAndTransactionalFailure(t *testing.T) {
	ctx, now, ns := t.Context(), time.Now().UTC().Truncate(time.Second), collectorNS()
	s := collectorDB(t, filepath.Join(t.TempDir(), "grants.sqlite"))
	p := sha256.Sum256([]byte("synthetic 1"))
	m := sha256.Sum256([]byte("synthetic 2"))
	other := sha256.Sum256([]byte("synthetic 3"))
	issue := func() string {
		t.Helper()
		id, err := s.InviteEmbedded(ctx, ns, "mobile", p, now)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	id := issue()
	if _, err := s.InviteEmbedded(ctx, ns, "mobile", other, now); !errors.Is(err, ErrConflict) {
		t.Fatal("duplicate invitation", err)
	}
	deny := func(n protocol.NamespaceBinding, node string, proof, machine [32]byte, at time.Time) {
		t.Helper()
		if agent, err := s.RedeemEmbedded(ctx, n, node, proof, machine, at); agent != "" || !errors.Is(err, ErrCollectorDenied) {
			t.Fatal("unexpected redemption", err)
		}
	}
	wrong := ns
	wrong.TailnetID = "another"
	deny(wrong, "mobile", p, m, now)
	deny(ns, "wrong", p, m, now)
	deny(ns, "mobile", other, m, now)
	deny(ns, "mobile", p, p, now)
	deny(ns, "mobile", p, m, now.Add(-time.Second))
	deny(ns, "mobile", p, m, now.Add(CollectorRequestTTL))
	if err := s.CancelInvitation(ctx, id, now); err != nil {
		t.Fatal(err)
	}
	deny(ns, "mobile", p, m, now)
	p = other
	id = issue()
	if got, err := s.EmbeddedState(ctx, ns, "mobile", id, m, now); err != nil || got != "missing" {
		t.Fatal("unspent invitation unavailable", err)
	}
	competing := sha256.Sum256([]byte("synthetic competitor"))
	if _, err := s.RequestMode(ctx, ns, "mobile", competing, now, protocol.AgentModeEmbedded); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RedeemEmbedded(ctx, ns, "mobile", p, m, now); !errors.Is(err, ErrConflict) {
		t.Fatal("expected conflict", err)
	}
	direct, _ := ingest.IdentityForMode(ns, "mobile", competing, protocol.AgentModeEmbedded)
	if err := s.Decide(ctx, direct, "deny", now); err != nil {
		t.Fatal(err)
	}
	agent, err := s.RedeemEmbedded(ctx, ns, "mobile", p, m, now)
	if err != nil {
		t.Fatal("failed reservation consumed the invitation", err)
	}
	if _, err := s.EmbeddedState(ctx, ns, "mobile", id, m, now.Add(CollectorRequestTTL)); !errors.Is(err, ErrCollectorDenied) {
		t.Fatal("expired receipt", err)
	}
	if err := s.Decide(ctx, agent, "approve", now.Add(CollectorRequestTTL)); !errors.Is(err, ErrCollectorDenied) {
		t.Fatal("late approval", err)
	}
}

func TestCollectorV2UpgradePreservesGrantsAndBackup(t *testing.T) {
	ctx, now, ns := t.Context(), time.Now().UTC().Truncate(time.Second), collectorNS()
	path := filepath.Join(t.TempDir(), "v2.sqlite")
	prev, err := openSQLite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	d := sha256.Sum256([]byte("old private writer"))
	a, n := ingest.IdentityForMode(ns, "mobile", d, protocol.AgentModeEmbedded)
	if _, err := prev.ExecContext(ctx, collectorSchema+collectorsV2+"INSERT INTO target VALUES(1,'one-scope')"); err != nil {
		t.Fatal(err)
	}
	_, err = prev.ExecContext(ctx, "INSERT INTO grants(agent,instance,node,digest,state,requested,deadline,decided) VALUES(?,?,'mobile',?,'active',?,?,?)", a, n.InstanceID, d[:], now.Unix(), now.Add(CollectorRequestTTL).Unix(), now.Unix())
	if err := errors.Join(err, prev.Close()); err != nil {
		t.Fatal(err)
	}
	if h, err := OpenExistingCollectorAccess(ctx, path, "one-scope"); h != nil || err == nil {
		t.Fatal("management migrated old store")
	}
	if h, err := OpenCollectorAccess(ctx, path, "other"); h != nil || !errors.Is(err, ErrConflict) {
		t.Fatal("wrong service migrated", err)
	}
	s := collectorDB(t, path)
	if err := s.Check(ctx, a, n.InstanceID, "mobile", d); err != nil {
		t.Fatal(err)
	}
	names, err := filepath.Glob(path + ".before-v3-*.sqlite")
	if err != nil || len(names) != 1 {
		t.Fatal("v2 backup", len(names), err)
	}
	db, err := openExistingSQLite(ctx, names[0])
	if err != nil {
		t.Fatal(err)
	}
	var version, count int
	err1 := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version)
	err2 := db.QueryRowContext(ctx, "SELECT count(*) FROM grants WHERE agent=? AND digest=? AND state='active'", a, d[:]).Scan(&count)
	if err := errors.Join(err1, err2, db.Close()); err != nil || version != 2 || count != 1 {
		t.Fatal("backup contents", err, version, count)
	}
}
