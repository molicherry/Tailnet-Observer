package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// CollectorAccess is separate from telemetry, the original pairing, and
// browser accounts. It is only opened by the private service or its local CLI.
type CollectorAccess struct {
	db        *sql.DB
	scope     string
	canImport bool
}

const (
	CollectorRequestTTL  = 10 * time.Minute
	MaxCollectors        = 50
	maxPendingCollectors = 50
)

var (
	ErrCollectorDenied = errors.New("collector access denied")
	ErrCollectorLimit  = errors.New("collector limit reached")
)

const collectorSchema = `
PRAGMA application_id = 0x544F4341;
CREATE TABLE target (id INTEGER PRIMARY KEY CHECK(id=1),scope TEXT NOT NULL);
CREATE TABLE grants (
	agent TEXT PRIMARY KEY NOT NULL,
	instance TEXT UNIQUE NOT NULL,
	node TEXT NOT NULL,
	digest BLOB UNIQUE NOT NULL CHECK(length(digest)=32),
	state TEXT NOT NULL CHECK(state IN ('pending','active','revoked','denied','expired')),
	requested INTEGER NOT NULL,
	deadline INTEGER NOT NULL,
	decided INTEGER,
	revoked INTEGER
);
CREATE UNIQUE INDEX active_node ON grants(node) WHERE state='active';
CREATE UNIQUE INDEX pending_node ON grants(node) WHERE state='pending';
PRAGMA user_version = 1;`

//go:embed collectors_v2.sql
var collectorsV2 string

//go:embed collectors_v3.sql
var collectorsV3 string

//go:embed collectors_v4.sql
var collectorsV4 string

// CollectorGrant deliberately has no credential, digest or IP address.
type CollectorGrant struct {
	AgentID     string     `json:"agent_id"`
	InstanceID  string     `json:"instance_id"`
	NodeID      string     `json:"node_id"`
	State       string     `json:"state"`
	RequestedAt time.Time  `json:"requested_at"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	DecidedAt   *time.Time `json:"decided_at,omitempty"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
}

func OpenCollectorAccess(ctx context.Context, path, scope string) (*CollectorAccess, error) {
	return openCollectorAccess(ctx, path, scope, true)
}

// OpenExistingCollectorAccess is for the local CLI and already initialized
// service profiles. It never creates, migrates or reseeds an authorization.
func OpenExistingCollectorAccess(ctx context.Context, path, scope string) (*CollectorAccess, error) {
	return openCollectorAccess(ctx, path, scope, false)
}

func openCollectorAccess(ctx context.Context, path, scope string, migrate bool) (*CollectorAccess, error) {
	if scope == "" {
		return nil, ErrInvalid
	}
	var db *sql.DB
	var err error
	if migrate {
		db, err = openSQLite(ctx, path)
	} else {
		db, err = openExistingSQLite(ctx, path)
	}
	if err != nil {
		return nil, err
	}
	// Back up existing grants before migrating. Never use the main monitoring
	// database or another target's grants as a source for this operation.
	var prior int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&prior); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	if !migrate && prior != 4 {
		return nil, errors.Join(errors.New("start the current Server to initialize or upgrade the collector store first"), db.Close())
	}
	if prior >= 1 && prior <= 3 {
		verify := func(conn *sql.DB) error {
			var app int
			if err := conn.QueryRowContext(ctx, "PRAGMA application_id").Scan(&app); err != nil {
				return err
			}
			if app != 0x544F4341 {
				return ErrInvalid
			}
			var actual string
			if err := conn.QueryRowContext(ctx, "SELECT scope FROM target WHERE id=1").Scan(&actual); err != nil {
				return err
			}
			if actual != scope {
				return ErrConflict
			}
			if prior >= 2 {
				if prior == 3 {
					if err := checkInvitations(ctx, conn); err != nil {
						return err
					}
				}
				return checkCollectorV2(ctx, conn)
			}
			var malformed bool
			if err := conn.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM grants WHERE substr(agent,1,3)<>'lc-' OR substr(instance,1,3)<>'li-')").Scan(&malformed); err != nil {
				return err
			}
			if malformed {
				return ErrInvalid
			}
			return nil
		}
		if err := verify(db); err != nil {
			return nil, errors.Join(err, db.Close())
		}
		if err := backupSQLite(ctx, db, path, prior, 0x544F4341, verify); err != nil {
			return nil, errors.Join(err, db.Close())
		}
	}
	err = transact(ctx, db, func(tx *sql.Tx) error {
		var version, app int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, "PRAGMA application_id").Scan(&app); err != nil {
			return err
		}
		if migrate && prior == 0 && version == 0 && app == 0 {
			var n int
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&n); err != nil {
				return err
			}
			if n != 0 {
				return ErrInvalid
			}
			if _, err := tx.ExecContext(ctx, collectorSchema+collectorsV2+collectorsV3+collectorsV4); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "INSERT INTO target(id,scope) VALUES(1,?)", scope)
			return err
		}
		if version > 4 {
			return fmt.Errorf("collector schema %d is newer than version 4. Upgrade or restore a compatible backup", version)
		}
		if app != 0x544F4341 || version != prior || version < 1 {
			return ErrInvalid
		}
		var actual string
		if err := tx.QueryRowContext(ctx, "SELECT scope FROM target WHERE id=1").Scan(&actual); err != nil {
			return err
		}
		if actual != scope {
			return ErrConflict
		}
		if version == 1 {
			if _, err := tx.ExecContext(ctx, collectorsV2); err != nil {
				return fmt.Errorf("migrate collector grants: %w", err)
			}
		}
		if err := checkCollectorV2(ctx, tx); err != nil {
			return err
		}
		if version < 3 {
			if _, err := tx.ExecContext(ctx, collectorsV3); err != nil {
				return fmt.Errorf("create embedded invitation ledger: %w", err)
			}
		}
		if err := checkInvitations(ctx, tx); err != nil {
			return err
		}
		if version < 4 {
			if _, err := tx.ExecContext(ctx, collectorsV4); err != nil {
				return fmt.Errorf("upgrade collector authorization slots: %w", err)
			}
		}
		var slots int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pragma_index_list('grants') AS idx
			WHERE name IN ('active_node','pending_node') AND
			EXISTS(SELECT 1 FROM pragma_index_info(idx.name) WHERE seqno=1 AND name='mode_slot')`).Scan(&slots); err != nil {
			return err
		}
		if slots != 2 {
			return ErrInvalid
		}
		var paired sql.NullString
		return tx.QueryRowContext(ctx, "SELECT paired_agent FROM target WHERE id=1").Scan(&paired)
	})
	if err != nil {
		return nil, errors.Join(fmt.Errorf("open collector authorization store: %w", err), db.Close())
	}
	return &CollectorAccess{db: db, scope: scope, canImport: migrate}, nil
}

func checkInvitations(ctx context.Context, db collectorQuerier) error {
	var n int
	return db.QueryRowContext(ctx, "SELECT count(*) FROM (SELECT id,node,proof,issued,expires,cancelled,claimed,agent FROM embedded_invitations LIMIT 0)").Scan(&n)
}

func checkCollectorV2(ctx context.Context, db collectorQuerier) error {
	var indexes int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM pragma_index_list('grants') AS idx
		WHERE name IN ('active_node','pending_node') AND "unique"=1 AND partial=1
		AND (SELECT count(*) FROM pragma_index_info(idx.name))=2`).Scan(&indexes); err != nil {
		return err
	}
	if indexes != 2 {
		return ErrInvalid
	}
	var valid int
	return db.QueryRowContext(ctx, "SELECT count(*) FROM (SELECT agent,instance,node,digest,state,requested,deadline,decided,revoked FROM grants LIMIT 0)").Scan(&valid)
}

func (s *CollectorAccess) Close() error { return s.db.Close() }
func (s *CollectorAccess) BoundTo(scope string) bool {
	return s != nil && scope != "" && s.scope == scope
}

// ImportPairedLite moves the existing pairing's write authority into the
// grant ledger once. A revoked grant remains the binding on every restart.
// There is no original request timestamp in the pairing file.
func (s *CollectorAccess) ImportPairedLite(ctx context.Context, scope string, ns protocol.NamespaceBinding, agent string, digest [32]byte) error {
	if !s.BoundTo(scope) || !ingest.ValidID(agent) || ingest.ValidCollectorID(agent) ||
		ingest.Target(ns) == nil || ns.LocalNodeID == ns.ServerNodeID || digest == [32]byte{} || digest == sha256.Sum256(nil) {
		return ErrInvalid
	}
	return transact(ctx, s.db, func(tx *sql.Tx) error {
		var imported sql.NullString
		if err := tx.QueryRowContext(ctx, "SELECT paired_agent FROM target WHERE id=1 AND scope=?", scope).Scan(&imported); err != nil {
			return err
		}
		if imported.Valid {
			var matches bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM grants WHERE agent=? AND instance=?
				AND node=? AND digest=? AND state IN ('active','revoked'))`, agent, ns.InstanceID, ns.LocalNodeID, digest[:]).Scan(&matches); err != nil {
				return err
			}
			if imported.String != agent || !matches {
				return ErrConflict
			}
			return nil
		}
		if !s.canImport {
			return ErrConflict
		}
		var conflict bool
		if err := tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM grants WHERE state='active')>=? OR
			EXISTS(SELECT 1 FROM embedded_invitations WHERE proof=?)`, MaxCollectors, digest[:]).Scan(&conflict); err != nil {
			return err
		}
		if conflict {
			return ErrConflict
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO grants(agent,instance,node,digest,state,requested,deadline)
			VALUES(?,?,?,?,'active',0,0)`, agent, ns.InstanceID, ns.LocalNodeID, digest[:]); err != nil {
			return fmt.Errorf("import paired Lite grant: %w", err)
		}
		_, err := tx.ExecContext(ctx, "UPDATE target SET paired_agent=? WHERE id=1", agent)
		return err
	})
}

// The pairing file predates derived IDs. Never treat an arbitrary legacy
// string as an authority, even if supplied by the administration CLI.
func checkExistingID(ctx context.Context, tx *sql.Tx, agent string) error {
	if ingest.ValidCollectorID(agent) {
		return nil
	}
	var ok bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM target WHERE id=1 AND paired_agent=?)", agent).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return ErrInvalid
	}
	return nil
}

// Request is idempotent for the same verified node and credential. A retry
// cannot extend its lifetime or reopen a rejected, expired or revoked request.
func (s *CollectorAccess) Request(ctx context.Context, target protocol.NamespaceBinding, node string, digest [32]byte, now time.Time) (string, error) {
	return s.RequestWriter(ctx, target, node, digest, now, false)
}

func (s *CollectorAccess) RequestWriter(ctx context.Context, target protocol.NamespaceBinding, node string, digest [32]byte, now time.Time, full bool) (string, error) {
	mode := protocol.AgentModeLite
	if full {
		mode = protocol.AgentModeFull
	}
	return s.RequestMode(ctx, target, node, digest, now, mode)
}

func (s *CollectorAccess) RequestMode(ctx context.Context, target protocol.NamespaceBinding, node string, digest [32]byte, now time.Time, mode protocol.AgentMode) (string, error) {
	agent, ns := ingest.IdentityForMode(target, node, digest, mode)
	if agent == "" || !ingest.ValidID(node) || node == target.ServerNodeID || ingest.Target(target) == nil ||
		digest == [32]byte{} || digest == sha256.Sum256(nil) || now.IsZero() {
		return "", ErrInvalid
	}
	var state string
	err := transact(ctx, s.db, func(tx *sql.Tx) error {
		var prevNode, prevAgent string
		var deadline int64
		err := tx.QueryRowContext(ctx, "SELECT agent,node,state,deadline FROM grants WHERE digest=?", digest[:]).Scan(&prevAgent, &prevNode, &state, &deadline)
		if err == nil {
			if prevNode != node || prevAgent != agent || (state != "active" && (state != "pending" || deadline <= now.Unix())) {
				return ErrCollectorDenied
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		state = "pending"
		return insertCollector(ctx, tx, ns, agent, node, digest, now)
	})
	if err != nil {
		return "", fmt.Errorf("request collector: %w", err)
	}
	return state, nil
}

func insertCollector(ctx context.Context, tx *sql.Tx, ns protocol.NamespaceBinding, agent, node string, digest [32]byte, now time.Time) error {
	// A bootstrap proof must never become a reusable writer credential,
	// including through a different collector's registration route.
	var reserved bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM embedded_invitations WHERE proof=?)", digest[:]).Scan(&reserved); err != nil {
		return err
	}
	if reserved {
		return ErrCollectorDenied
	}
	if _, err := tx.ExecContext(ctx, "UPDATE grants SET state='expired' WHERE state='pending' AND deadline<=?", now.Unix()); err != nil {
		return err
	}
	var count int
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT count(*),count(*) FILTER (WHERE node=? AND mode_slot=?)>0 FROM grants WHERE state='pending'", node, agent[:3]).Scan(&count, &exists); err != nil {
		return err
	}
	if exists {
		return ErrConflict
	}
	if count >= maxPendingCollectors {
		return ErrCollectorLimit
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO grants(agent,instance,node,digest,state,requested,deadline)
			VALUES(?,?,?,?,'pending',?,?)`, agent, ns.InstanceID, node, digest[:], now.Unix(), now.Add(CollectorRequestTTL).Unix())
	return err
}

// Decide never replaces a live instance implicitly. A stale page or a
// repeated approval cannot change another request, even on the same device.
func (s *CollectorAccess) Decide(ctx context.Context, agent, decision string, now time.Time) error {
	if !ingest.ValidCollectorID(agent) && (decision != "revoke" || !ingest.ValidID(agent)) || now.IsZero() {
		return ErrInvalid
	}
	start := time.Now()
	return transact(ctx, s.db, func(tx *sql.Tx) error {
		var query string
		switch decision {
		case "approve":
			var count int
			var duplicate bool
			if err := tx.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER (WHERE node=(SELECT node FROM grants WHERE agent=?) AND mode_slot=?)>0
				FROM grants WHERE state='active'`, agent, agent[:3]).Scan(&count, &duplicate); err != nil {
				return err
			}
			if duplicate {
				return ErrConflict
			}
			if count >= MaxCollectors {
				return ErrCollectorLimit
			}
			query = "UPDATE grants SET state='active',decided=?1 WHERE agent=?2 AND state='pending' AND requested<=?1 AND deadline>?1"
		case "deny":
			query = "UPDATE grants SET state='denied',decided=?1 WHERE agent=?2 AND state='pending' AND requested<=?1 AND deadline>?1"
		case "revoke":
			if err := checkExistingID(ctx, tx, agent); err != nil {
				return err
			}
			query = "UPDATE grants SET state='revoked',revoked=?1 WHERE agent=?2 AND state='active'"
		default:
			return ErrInvalid
		}
		// Include time spent waiting for another process's write lock.
		result, err := tx.ExecContext(ctx, query, now.Add(time.Since(start)).Unix(), agent)
		if err != nil {
			return fmt.Errorf("update collector authorization: %w", err)
		}
		n, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("confirm collector decision: %w", err)
		}
		if n != 1 {
			return ErrCollectorDenied
		}
		return nil
	})
}

// Replace exchanges exactly the two grants reviewed by the administrator.
// WithWriter and the administration CLI take the same immediate write lock.
// No other writer can observe the gap, and errors restore the previous grant.
func (s *CollectorAccess) Replace(ctx context.Context, node, previous, next string, now time.Time) error {
	if !ingest.ValidID(node) || !ingest.ValidID(previous) || !ingest.ValidCollectorID(next) ||
		previous == next || ingest.WriterMode(previous) != ingest.WriterMode(next) || now.IsZero() {
		return ErrInvalid
	}
	start := time.Now()
	return transact(ctx, s.db, func(tx *sql.Tx) error {
		if err := checkExistingID(ctx, tx, previous); err != nil {
			return err
		}
		// The clock includes the time spent waiting for the transaction lock.
		change := func(query, agent string) error {
			result, err := tx.ExecContext(ctx, query, now.Add(time.Since(start)).Unix(), agent, node)
			if err != nil {
				return fmt.Errorf("replace collector authorization: %w", err)
			}
			n, err := result.RowsAffected()
			if err != nil {
				return fmt.Errorf("confirm collector replacement: %w", err)
			}
			if n != 1 {
				return ErrConflict
			}
			return nil
		}
		// The second change can consume only the slot released by the first,
		// even at MaxCollectors. Neither grant can be resurrected.
		if err := change("UPDATE grants SET state='revoked',revoked=?1 WHERE agent=?2 AND node=?3 AND state='active'", previous); err != nil {
			return err
		}
		return change("UPDATE grants SET state='active',decided=?1 WHERE agent=?2 AND node=?3 AND state='pending' AND requested<=?1 AND deadline>?1", next)
	})
}

func (s *CollectorAccess) List(ctx context.Context, now time.Time, audit bool) ([]CollectorGrant, error) {
	query := `SELECT agent,instance,node,state,requested,deadline,decided,revoked FROM grants
		WHERE state='active' OR (state='pending' AND deadline>?)`
	if audit {
		query += ` OR agent IN (SELECT agent FROM grants WHERE state NOT IN ('active','pending') OR
			(state='pending' AND deadline<=?1) ORDER BY coalesce(revoked,decided,deadline) DESC LIMIT 25)`
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY requested,agent", now.Unix())
	if err != nil {
		return nil, fmt.Errorf("read collector authorizations: %w", err)
	}
	defer rows.Close()
	var grants []CollectorGrant
	for rows.Next() {
		var g CollectorGrant
		var at, deadline int64
		var decided, revoked sql.NullInt64
		if err := rows.Scan(&g.AgentID, &g.InstanceID, &g.NodeID, &g.State, &at, &deadline, &decided, &revoked); err != nil {
			return nil, fmt.Errorf("read collector: %w", err)
		}
		if at != 0 {
			g.RequestedAt = time.Unix(at, 0).UTC()
		}
		if g.State == "pending" && deadline <= now.Unix() {
			g.State = "expired"
		}
		if g.State == "pending" || g.State == "expired" {
			t := time.Unix(deadline, 0).UTC()
			g.ExpiresAt = &t
		}
		if decided.Valid {
			t := time.Unix(decided.Int64, 0).UTC()
			g.DecidedAt = &t
		}
		if revoked.Valid {
			t := time.Unix(revoked.Int64, 0).UTC()
			g.RevokedAt = &t
		}
		grants = append(grants, g)
	}
	return grants, rows.Err()
}

func (s *CollectorAccess) Check(ctx context.Context, agent, instance, node string, digest [32]byte) error {
	return checkWriter(ctx, s.db, agent, instance, node, digest)
}

type collectorQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func checkWriter(ctx context.Context, q collectorQuerier, agent, instance, node string, digest [32]byte) error {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM grants
		WHERE agent=? AND instance=? AND node=? AND digest=? AND state='active')`, agent, instance, node, digest[:]).Scan(&ok)
	if err != nil {
		return fmt.Errorf("check collector authorization: %w", err)
	}
	if !ok {
		return ErrCollectorDenied
	}
	return nil
}

// WithWriter rechecks after body decoding. An immediate SQLite transaction
// serializes a local CLI or Web revocation with the final monitoring commit.
// The callback must do only local DB work and never wait for an HTTP peer.
func (s *CollectorAccess) WithWriter(ctx context.Context, agent, instance, node string, digest [32]byte, commit func() error) error {
	return transact(ctx, s.db, func(tx *sql.Tx) error {
		if err := checkWriter(ctx, tx, agent, instance, node, digest); err != nil {
			return err
		}
		return commit()
	})
}
