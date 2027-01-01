package storage

import (
	"crypto/sha256"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
)

func TestCollectorV3PairedImportAndDurableRevocation(t *testing.T) {
	ctx, path := t.Context(), filepath.Join(t.TempDir(), "collectors.sqlite")
	ns, now := collectorNS(), time.Now().UTC()
	const scope, id = "one-scope", "fc-not-a-derived-id"
	digest := sha256.Sum256([]byte("paired Lite"))
	fullKey := sha256.Sum256([]byte("independent Full grant"))
	full, f := ingest.WriterIdentity(ns, ns.LocalNodeID, fullKey, true)
	old, err := openSQLite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.ExecContext(ctx, collectorSchema+collectorsV2+collectorsV3+"INSERT INTO target VALUES(1,'one-scope')"); err != nil {
		t.Fatal(err)
	}
	if _, err := old.ExecContext(ctx, `INSERT INTO grants(agent,instance,node,digest,state,requested,deadline,decided)
		VALUES(?,?,?,?,'active',?,?,?)`, full, f.InstanceID, f.LocalNodeID, fullKey[:], now.Unix(), now.Unix(), now.Unix()); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	if c, err := OpenExistingCollectorAccess(ctx, path, scope); err == nil || c != nil {
		t.Fatal("CLI upgraded old ledger")
	}
	s, err := OpenCollectorAccess(ctx, path, scope)
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(path + ".before-v4-*.sqlite")
	if err != nil || len(files) != 1 {
		t.Fatal("missing pre-upgrade backup", err)
	}
	backup, err := openExistingSQLite(ctx, files[0])
	if err != nil {
		t.Fatal(err)
	}
	var version int
	if err := backup.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != 3 {
		t.Fatal("wrong backup version", err)
	}
	if err := checkWriter(ctx, backup, full, f.InstanceID, f.LocalNodeID, fullKey); err != nil {
		t.Fatal("missing backed up Full grant", err)
	}
	if err := backup.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.ImportPairedLite(ctx, scope, ns, id, digest); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.ImportPairedLite(ctx, scope, ns, id, fullKey); !errors.Is(err, ErrConflict) {
		t.Fatal("changed credentials accepted", err)
	}
	if err := s.ImportPairedLite(ctx, scope, ns, "another", digest); !errors.Is(err, ErrConflict) {
		t.Fatal("changed pairing accepted", err)
	}
	if err := s.Decide(ctx, "unknown", "revoke", now); !errors.Is(err, ErrInvalid) {
		t.Fatal("unbound legacy ID accepted", err)
	}
	if err := s.Check(ctx, id, ns.InstanceID, ns.LocalNodeID, digest); err != nil {
		t.Fatal(err)
	}
	cli, err := OpenExistingCollectorAccess(ctx, path, scope)
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.Decide(ctx, id, "revoke", now); err != nil {
		t.Fatal(err)
	}
	if err := cli.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = collectorDB(t, path)
	if err := s.ImportPairedLite(ctx, scope, ns, id, digest); err != nil {
		t.Fatal(err)
	}
	if err := s.Check(ctx, id, ns.InstanceID, ns.LocalNodeID, digest); !errors.Is(err, ErrCollectorDenied) {
		t.Fatal("writer resurrected", err)
	}
	if _, err := s.Request(ctx, ns, ns.LocalNodeID, digest, now); !errors.Is(err, ErrCollectorDenied) {
		t.Fatal("revoked credential accepted", err)
	}
	grants, err := s.List(ctx, now, false)
	if err != nil || len(grants) != 1 || grants[0].AgentID != full {
		t.Fatal("wrong remaining active grants", err)
	}
	all, err := s.List(ctx, now, true)
	if err != nil || len(all) != 2 || all[0].State != "revoked" || all[0].RevokedAt == nil || !all[0].RequestedAt.IsZero() {
		t.Fatal("incomplete audit after revocation", err)
	}
	if err := s.WithWriter(ctx, full, f.InstanceID, f.LocalNodeID, fullKey, func() error { return nil }); err != nil {
		t.Fatal("Full grant invalidated", err)
	}
}

func TestBoundCollectorStoreCannotSeedAnEmptyLedger(t *testing.T) {
	ctx, path := t.Context(), filepath.Join(t.TempDir(), "collectors.sqlite")
	const scope = "one-scope"
	s, err := OpenCollectorAccess(ctx, path, scope)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenExistingCollectorAccess(ctx, path, scope)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("old credential"))
	if err := s.ImportPairedLite(ctx, scope, collectorNS(), "old", digest); !errors.Is(err, ErrConflict) {
		t.Fatal("unexpected import on an established profile", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCollectorPairedLiteConcurrentReplacement(t *testing.T) {
	ctx, ns, now := t.Context(), collectorNS(), time.Now().UTC()
	path := filepath.Join(t.TempDir(), "collectors.sqlite")
	const id = "fc-legacy"
	digest := sha256.Sum256([]byte("paired writer"))
	next := sha256.Sum256([]byte("new writer"))
	agent, target := ingest.CollectorIdentity(ns, ns.LocalNodeID, next)
	a, b := collectorDB(t, path), collectorDB(t, path)
	if err := a.ImportPairedLite(ctx, "one-scope", ns, id, digest); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Request(ctx, ns, ns.LocalNodeID, next, now); err != nil {
		t.Fatal(err)
	}
	if err := b.Decide(ctx, agent, "approve", now); !errors.Is(err, ErrConflict) {
		t.Fatal("second Lite approved without replacement", err)
	}
	ch := make(chan error, 2)
	for _, db := range []*CollectorAccess{a, b} {
		go func() { ch <- db.Replace(ctx, ns.LocalNodeID, id, agent, now) }()
	}
	one, two := <-ch, <-ch
	if !(one == nil && errors.Is(two, ErrConflict) || two == nil && errors.Is(one, ErrConflict)) {
		t.Fatal("replacement not atomic", one, two)
	}
	if err := a.ImportPairedLite(ctx, "one-scope", ns, id, digest); err != nil {
		t.Fatal(err)
	}
	if err := b.Check(ctx, id, ns.InstanceID, ns.LocalNodeID, digest); !errors.Is(err, ErrCollectorDenied) {
		t.Fatal("old key remained active", err)
	}
	if err := b.Check(ctx, agent, target.InstanceID, target.LocalNodeID, next); err != nil {
		t.Fatal(err)
	}
}
