package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// EnableHost is a local administrative decision. The random salt has no
// corresponding bearer. No pending self-enrollment or usable token exists.
func (s *CollectorAccess) EnableHost(ctx context.Context, target protocol.NamespaceBinding, mode protocol.AgentMode, now time.Time) error {
	if ingest.Target(target) == nil || target.LocalNodeID == target.ServerNodeID || now.IsZero() ||
		(mode != protocol.AgentModeLite && mode != protocol.AgentModeFull) {
		return ErrInvalid
	}
	var salt [32]byte
	rand.Read(salt[:])
	agent, ns := ingest.IdentityForMode(target, target.ServerNodeID, salt, mode)
	return transact(ctx, s.db, func(tx *sql.Tx) error {
		// Unlike network grants, sharing one daemon allows just one mode.
		var count int
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE state='active'),
			count(*) FILTER (WHERE node=?)>0 FROM grants WHERE state IN ('active','pending')`, target.ServerNodeID).Scan(&count, &exists); err != nil {
			return err
		}
		if exists {
			return ErrConflict
		}
		if count >= MaxAdditionalCollectors {
			return ErrCollectorLimit
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO grants(agent,instance,node,digest,state,requested,deadline,decided)
			VALUES(?,?,?,?,'active',?,?,?)`, agent, ns.InstanceID, target.ServerNodeID, salt[:], now.Unix(), now.Unix(), now.Unix())
		return err
	})
}

// HostWriter binds a local sampler to exactly one active grant. A final
// WithWriter check serializes revocation with registration and persistence.
type HostWriter struct {
	Agent     string
	Namespace protocol.NamespaceBinding
	salt      [32]byte
}

func (s *CollectorAccess) Host(ctx context.Context, target protocol.NamespaceBinding) (HostWriter, error) {
	if ingest.Target(target) == nil || target.LocalNodeID == target.ServerNodeID {
		return HostWriter{}, ErrInvalid
	}
	var agent, instance string
	var salt []byte
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT agent, instance, digest, count(*) OVER()
		FROM grants WHERE node=? AND state='active'`, target.ServerNodeID).Scan(&agent, &instance, &salt, &n)
	if errors.Is(err, sql.ErrNoRows) {
		return HostWriter{}, nil
	}
	if err != nil {
		return HostWriter{}, err
	}
	if n != 1 || len(salt) != 32 || !ingest.ValidCollectorID(agent) || ingest.EmbeddedCollector(agent) {
		return HostWriter{}, ErrConflict
	}
	w := HostWriter{salt: [32]byte(salt)}
	w.Agent, w.Namespace = ingest.IdentityForMode(target, target.ServerNodeID, w.salt, ingest.WriterMode(agent))
	if agent != w.Agent || instance != w.Namespace.InstanceID {
		return HostWriter{}, ErrConflict
	}
	return w, nil
}

func (s *CollectorAccess) WithHostWriter(ctx context.Context, w HostWriter, commit func() error) error {
	ns := w.Namespace
	if w.Agent == "" || ns.LocalNodeID != ns.ServerNodeID || commit == nil {
		return ErrInvalid
	}
	return s.WithWriter(ctx, w.Agent, ns.InstanceID, ns.ServerNodeID, w.salt, commit)
}
