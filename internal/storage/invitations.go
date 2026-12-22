package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func validInvitation(target protocol.NamespaceBinding, node string, proof [32]byte, now time.Time) bool {
	return ingest.Target(target) != nil && ingest.ValidID(node) && node != target.ServerNodeID &&
		proof != [32]byte{} && proof != sha256.Sum256(nil) && !now.IsZero()
}

// InviteEmbedded is only called by the server operator. Holding a ticket does
// not grant telemetry access. A successful exchange still requires approval.
func (s *CollectorAccess) InviteEmbedded(ctx context.Context, target protocol.NamespaceBinding, node string, proof [32]byte, now time.Time) (string, error) {
	if !validInvitation(target, node, proof, now) {
		return "", ErrInvalid
	}
	id := ingest.InvitationID(target, node, proof)
	err := transact(ctx, s.db, func(tx *sql.Tx) error {
		var used bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM grants WHERE digest=?1) OR EXISTS(SELECT 1 FROM embedded_invitations WHERE proof=?1)", proof[:]).Scan(&used); err != nil {
			return err
		}
		if used {
			return ErrCollectorDenied
		}
		var count int
		var duplicate bool
		if err := tx.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER (WHERE node=?)>0
			FROM embedded_invitations WHERE claimed IS NULL AND cancelled IS NULL AND expires>?`, node, now.Unix()).Scan(&count, &duplicate); err != nil {
			return err
		}
		if duplicate {
			return ErrConflict
		}
		if count >= maxPendingCollectors {
			return ErrCollectorLimit
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO embedded_invitations(id,node,proof,issued,expires) VALUES(?,?,?,?,?)`,
			id, node, proof[:], now.Unix(), now.Add(CollectorRequestTTL).Unix())
		return err
	})
	if err != nil {
		return "", fmt.Errorf("create embedded invitation: %w", err)
	}
	return id, nil
}

func (s *CollectorAccess) CancelInvitation(ctx context.Context, id string, now time.Time) error {
	if !ingest.ValidInvitation(id) || now.IsZero() {
		return ErrInvalid
	}
	result, err := s.db.ExecContext(ctx, `UPDATE embedded_invitations SET cancelled=?1
		WHERE id=?2 AND claimed IS NULL AND cancelled IS NULL AND issued<=?1 AND expires>?1`, now.Unix(), id)
	if err != nil {
		return fmt.Errorf("cancel embedded invitation: %w", err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.Join(ErrCollectorDenied, err)
	}
	return nil
}

// RedeemEmbedded writes the pending identity and the consumption receipt
// together. Two competing clients cannot reserve or activate the same slot.
func (s *CollectorAccess) RedeemEmbedded(ctx context.Context, target protocol.NamespaceBinding, node string, proof, machine [32]byte, now time.Time) (string, error) {
	if !validInvitation(target, node, proof, now) || !validInvitation(target, node, machine, now) || machine == proof {
		return "", ErrCollectorDenied
	}
	id := ingest.InvitationID(target, node, proof)
	agent, ns := ingest.IdentityForMode(target, node, machine, protocol.AgentModeEmbedded)
	start := time.Now()
	err := transact(ctx, s.db, func(tx *sql.Tx) error {
		at := now.Add(time.Since(start))
		var ok bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM embedded_invitations
			WHERE id=?1 AND node=?2 AND proof=?3 AND issued<=?4 AND expires>?4 AND claimed IS NULL AND cancelled IS NULL)
			AND NOT EXISTS(SELECT 1 FROM grants WHERE digest=?5)`, id, node, proof[:], at.Unix(), machine[:]).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return ErrCollectorDenied
		}
		if err := insertCollector(ctx, tx, ns, agent, node, machine, at); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `UPDATE embedded_invitations SET claimed=?1,agent=?2
			WHERE id=?3 AND claimed IS NULL AND cancelled IS NULL AND expires>?1`, now.Add(time.Since(start)).Unix(), agent, id)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return errors.Join(ErrCollectorDenied, err)
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("redeem embedded invitation: %w", err)
	}
	return agent, nil
}

// EmbeddedState uses the independent machine credential and the WhoIs node.
// A previous grant, even if expired, must never be resurrected by retry.
func (s *CollectorAccess) EmbeddedState(ctx context.Context, target protocol.NamespaceBinding, node, id string, machine [32]byte, now time.Time) (string, error) {
	if !validInvitation(target, node, machine, now) || !ingest.ValidInvitation(id) {
		return "", ErrCollectorDenied
	}
	agent, ns := ingest.IdentityForMode(target, node, machine, protocol.AgentModeEmbedded)
	var state string
	var deadline int64
	// Only an unspent, valid invitation may cause a new registration. A lost
	// local file or an unrelated token_ref must not trigger a second claim.
	err := s.db.QueryRowContext(ctx, `SELECT coalesce(g.state,'missing'),coalesce(g.deadline,b.expires)
		FROM embedded_invitations b LEFT JOIN grants g ON g.agent=b.agent
		WHERE b.id=?1 AND b.node=?2 AND b.cancelled IS NULL AND b.issued<=?3 AND
		((b.claimed IS NULL AND b.expires>?3 AND b.proof<>?6) OR
		 (g.agent=?4 AND g.instance=?5 AND g.node=b.node AND g.digest=?6))`,
		id, node, now.Unix(), agent, ns.InstanceID, machine[:]).Scan(&state, &deadline)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrCollectorDenied
	}
	if err != nil {
		return "", fmt.Errorf("read embedded approval: %w", err)
	}
	if state != "active" && ((state != "pending" && state != "missing") || deadline <= now.Unix()) {
		return "", ErrCollectorDenied
	}
	return state, nil
}
