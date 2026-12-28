package storage

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	_ "modernc.org/sqlite"
)

//go:embed server_v1.sql
var serverV1 string

//go:embed server_v2.sql
var serverV2 string

//go:embed server_v3.sql
var serverV3 string

//go:embed server_v4.sql
var serverV4 string

//go:embed server_v5.sql
var serverV5 string

const serverSchema = 5

var (
	ErrConflict     = errors.New("conflicting registration or telemetry")
	ErrUnregistered = errors.New("agent is not registered")
	ErrInvalid      = errors.New("invalid registration or telemetry")
)

// Store owns the SQLite database of one Observer Server (PRD D09).
type Store struct {
	db, reader *sql.DB
	disk       diskMonitor
}

// Node describes one registered collector. Both pointers are nil until the
// first usable snapshot. An absent collector is not evidence of a VPN outage.
type Node struct {
	Queue         *protocol.QueueHealth  `json:"-"`
	ClientVersion string                 `json:"-"`
	AgentID       string                 `json:"agent_id"`
	SessionID     string                 `json:"-"`
	InstanceID    string                 `json:"instance_id"`
	NodeID        string                 `json:"node_id"`
	Snapshot      *protocol.NodeSnapshot `json:"snapshot"`
	ReceivedAt    *time.Time             `json:"received_at"`
}

// Keep the v5 JSON shape readable by older servers. Only the private
// administrator's roster may expose the extra fields, never raw node APIs.
type storedSnapshot struct {
	*protocol.NodeSnapshot
	ClientVersion string `json:"observer_client_version,omitempty"`
	Queue         string `json:"observer_queue_v1,omitempty"`
}

// Open creates or reopens a disk-backed Server database. The parent directory
// must be application-private. Never interpret a configured path as a DSN.
func Open(ctx context.Context, path string) (*Store, error) {
	return OpenWithLimits(ctx, path, DiskLimits{})
}

// OpenWithLimits adds optional local monitoring-store limits before migrations.
func OpenWithLimits(ctx context.Context, path string, limits DiskLimits) (*Store, error) {
	if !limits.Valid() {
		return nil, ErrInvalid
	}
	db, err := openSQLiteMode(ctx, path, false, limits)
	if err != nil {
		return nil, err
	}
	if err := limits.verify(ctx, db); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	if err := initialize(ctx, db, path); err != nil {
		return nil, errors.Join(fmt.Errorf("initialize server database: %w", err), db.Close())
	}
	reader, err := openHistoryReader(path)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("open history reader: %w", err), db.Close())
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, errors.Join(err, db.Close(), reader.Close())
	}
	return &Store{db: db, reader: reader, disk: diskMonitor{path: abs, limits: limits}}, nil
}

func openSQLite(ctx context.Context, path string) (*sql.DB, error) {
	return openSQLiteMode(ctx, path, false, DiskLimits{})
}

func openExistingSQLite(ctx context.Context, path string) (*sql.DB, error) {
	return openSQLiteMode(ctx, path, true, DiskLimits{})
}

func openSQLiteMode(ctx context.Context, path string, existing bool, limits DiskLimits) (*sql.DB, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(path) == "" || path == ":memory:" || strings.HasPrefix(path, "file:") {
		return nil, ErrInvalid
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve server database: %w", err)
	}
	flags := os.O_RDWR
	if !existing {
		flags |= os.O_CREATE
		if err := os.MkdirAll(filepath.Dir(abs), 0700); err != nil {
			return nil, fmt.Errorf("create server directory: %w", err)
		}
	}
	file, err := os.OpenFile(abs, flags, 0600)
	if err != nil {
		return nil, fmt.Errorf("open server file: %w", err)
	}
	if err := file.Close(); err != nil {
		return nil, fmt.Errorf("close server file: %w", err)
	}

	uri := sqliteFile(abs)
	uri.RawQuery = "_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(FULL)&_txlock=immediate"
	if existing {
		uri.RawQuery += "&mode=rw"
	}
	options, err := limits.writerOptions(ctx, uri.String())
	if err != nil {
		return nil, err
	}
	uri.RawQuery += options
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, fmt.Errorf("open server database: %w", err)
	}
	// Transactions are short. Keep writes ordered even if multiple HTTP
	// clients register or retry the same batch concurrently.
	db.SetMaxOpenConns(1)
	return db, nil
}

// Use an escaped file URI, including the leading slash on Windows.
func sqliteFile(abs string) url.URL {
	uri := url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}
	if !strings.HasPrefix(uri.Path, "/") {
		uri.Path = "/" + uri.Path
	}
	return uri
}

func initialize(ctx context.Context, db *sql.DB, path string) error {
	var version, appID int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > serverSchema {
		return fmt.Errorf("server schema %d is newer than version %d. Upgrade the server or restore a compatible backup", version, serverSchema)
	}
	if err := db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&appID); err != nil {
		return err
	}
	if version == 0 && appID == 0 {
		var objects int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_schema").Scan(&objects); err != nil {
			return err
		}
		if objects != 0 {
			return errors.New("refusing to initialize a nonempty, unversioned database")
		}
		if _, err := db.ExecContext(ctx, "PRAGMA auto_vacuum=INCREMENTAL"); err != nil {
			return err
		}
	} else if version < 1 || appID != 0x544F5356 {
		return errors.New("not an Observer Server database")
	}
	if version > 0 && version < serverSchema {
		if err := backupServer(ctx, db, path, version); err != nil {
			return fmt.Errorf("back up server before migration: %w", err)
		}
	} else if version == serverSchema {
		if err := verifyServerSchema(ctx, db, version); err != nil {
			return err
		}
	}
	var journal string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&journal); err != nil {
		return err
	}
	if journal != "wal" {
		return errors.New("server database requires SQLite WAL")
	}
	if version < serverSchema {
		return transact(ctx, db, func(tx *sql.Tx) error {
			if version == 0 {
				if _, err := tx.ExecContext(ctx, serverV1); err != nil {
					return fmt.Errorf("create server schema: %w", err)
				}
			}
			if version < 2 {
				if _, err := tx.ExecContext(ctx, serverV2); err != nil {
					return fmt.Errorf("create history schema: %w", err)
				}
			}
			if version < 3 {
				if _, err := tx.ExecContext(ctx, serverV3); err != nil {
					return fmt.Errorf("create history rollups: %w", err)
				}
			}
			if version < 4 {
				if _, err := tx.ExecContext(ctx, serverV4); err != nil {
					return fmt.Errorf("create core history: %w", err)
				}
			}
			if _, err := tx.ExecContext(ctx, serverV5); err != nil {
				return fmt.Errorf("create passive history: %w", err)
			}
			return verifyServerSchema(ctx, tx, serverSchema)
		})
	}
	return nil
}

// The application ID and version alone cannot establish that the required
// tables, columns and triggers were installed. Prepare without reading rows.
func verifyServerSchema(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, version int) error {
	checks := []string{
		`SELECT id,control_url,tailnet_id,bound_ns FROM server_tailnet LIMIT 0`,
		`SELECT agent_id,instance_id,node_id,registered_ns,snapshot,session_id,last_sequence,observed_ns,received_ns FROM agents LIMIT 0`,
		`SELECT agent_id,session_id FROM retired_sessions LIMIT 0`,
		`SELECT agent_id,session_id,sequence,digest,sent_at,received_ns FROM batches LIMIT 0`,
		`SELECT agent_id,session_id,sequence,received_ns,quarantined,payload FROM events LIMIT 0`,
	}
	triggers := []string{"retire_old_session"}
	if version >= 2 {
		checks = append(checks,
			`SELECT states,digest FROM link_states LIMIT 0`,
			`SELECT id,agent_id,namespace,session_id,sequence,boot_id,captured_ns,monotonic_ns,gap_before,state_digest,observed FROM link_frames LIMIT 0`)
		triggers = append(triggers, "release_link_states")
	}
	if version >= 3 {
		checks = append(checks, `SELECT revision,agent_id,namespace,hour_s FROM link_pending LIMIT 0`,
			`SELECT agent_id,namespace,hour_s,revision,summary,minutes FROM link_rollups LIMIT 0`)
	}
	if version >= 4 {
		checks = append(checks, `SELECT first_sequence FROM batches LIMIT 0`)
		checks = append(checks, `SELECT core_observed_ns FROM events LIMIT 0`)
		checks = append(checks, `SELECT event_count,core_source,core_counters,event_gap FROM link_frames LIMIT 0`)
		triggers = append(triggers, "release_full_events")
	}
	if version >= 5 {
		checks = append(checks, `SELECT passive FROM link_frames LIMIT 0`)
	}
	for _, stmt := range checks {
		rows, err := q.QueryContext(ctx, stmt)
		if err != nil {
			return fmt.Errorf("verify version %d schema: %w", version, err)
		}
		if err := rows.Close(); err != nil {
			return err
		}
	}
	for _, name := range triggers {
		var found int
		if err := q.QueryRowContext(ctx, `SELECT 1 FROM sqlite_schema WHERE type='trigger' AND name=?`, name).Scan(&found); err != nil {
			return fmt.Errorf("verify server trigger %s: %w", name, err)
		}
	}
	return nil
}

func (s *Store) Close() error { return errors.Join(s.reader.Close(), s.db.Close()) }

func transact(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) (err error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() {
		if e := tx.Rollback(); e != nil && !errors.Is(e, sql.ErrTxDone) {
			err = errors.Join(err, fmt.Errorf("rollback transaction: %w", e))
		}
	}()
	if err = fn(tx); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}

// Register binds an authenticated identity. Retries cannot change a binding
// or erase a previous snapshot. No agent credential is stored.
func (s *Store) Register(ctx context.Context, agentID, instanceID string, binding protocol.TailnetBinding) error {
	if strings.TrimSpace(agentID) == "" || strings.TrimSpace(instanceID) == "" || binding.Validate() != nil {
		return ErrInvalid
	}
	return transact(ctx, s.db, func(tx *sql.Tx) error {
		now := time.Now().UnixNano()
		if _, err := tx.ExecContext(ctx, `INSERT INTO server_tailnet(id,control_url,tailnet_id,bound_ns)
			VALUES(1,?,?,?) ON CONFLICT(id) DO NOTHING`, binding.ControlURL, binding.TailnetID, now); err != nil {
			return fmt.Errorf("bind tailnet: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO agents(agent_id,instance_id,node_id,registered_ns)
			VALUES(?,?,?,?) ON CONFLICT(agent_id) DO NOTHING`, agentID, instanceID, binding.NodeID, now); err != nil {
			return fmt.Errorf("register agent: %w", err)
		}
		return verifyBinding(ctx, tx, agentID, instanceID, binding)
	})
}

// CheckRegistration is read-only. A request for a fallback grant must never
// create, modify or infer a registration from the proposed public host.
func (s *Store) CheckRegistration(ctx context.Context, agentID, instanceID, nodeID, tailnetID string) error {
	var matches bool
	err := s.reader.QueryRowContext(ctx, `SELECT instance_id=? AND node_id=? AND tailnet_id=?
		FROM agents CROSS JOIN server_tailnet WHERE agent_id=?`, instanceID, nodeID, tailnetID, agentID).Scan(&matches)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrUnregistered
	}
	if err != nil {
		return fmt.Errorf("check existing registration: %w", err)
	}
	if !matches {
		return ErrConflict
	}
	return nil
}

func verifyBinding(ctx context.Context, tx *sql.Tx, agentID, instanceID string, b protocol.TailnetBinding) error {
	var matches bool
	err := tx.QueryRowContext(ctx, `SELECT instance_id=? AND node_id=? AND control_url=? AND tailnet_id=?
		FROM agents CROSS JOIN server_tailnet WHERE agent_id=?`, instanceID, b.NodeID, b.ControlURL, b.TailnetID, agentID).Scan(&matches)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrUnregistered
	}
	if err != nil {
		return fmt.Errorf("read agent binding: %w", err)
	}
	if !matches {
		return ErrConflict
	}
	return nil
}

// Nodes returns the last usable snapshot per registered agent, in stable order.
func (s *Store) Nodes(ctx context.Context, tailnetID string) ([]Node, error) {
	return s.nodes(ctx, tailnetID, nil, "", "")
}

// AuthorizedNodes excludes inactive identities in SQL, before allocating or
// decoding any snapshot. A missing allowlist must never select every agent.
func (s *Store) AuthorizedNodes(ctx context.Context, tailnetID string, agents []string) ([]Node, error) {
	if len(agents) == 0 || len(agents) > MaxAdditionalCollectors+1 {
		return nil, ErrInvalid
	}
	return s.nodes(ctx, tailnetID, agents, "", "")
}

// ProjectionNodes keeps the selected adjacency list and at most one edge
// pointing back to it per other collector. Discard unrelated peers per row,
// before retaining the next snapshot. All rows share one SQLite read view.
func (s *Store) ProjectionNodes(ctx context.Context, tailnetID string, agents []string, selected, node string) ([]Node, error) {
	if len(agents) == 0 || len(agents) > MaxAdditionalCollectors+1 || selected == "" || node == "" {
		return nil, ErrInvalid
	}
	return s.nodes(ctx, tailnetID, agents, selected, node)
}

func (s *Store) nodes(ctx context.Context, tailnetID string, agents []string, selected, node string) ([]Node, error) {
	nodes := make([]Node, 0)
	err := s.visitNodes(ctx, tailnetID, agents, selected, node, func(n Node) error {
		nodes = append(nodes, n)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return nodes, nil
}

// VisitAuthorizedNodes uses a single read view and releases each decoded
// snapshot in turn. The visitor must only project in memory, without I/O.
func (s *Store) VisitAuthorizedNodes(ctx context.Context, tailnetID string, agents []string, visit func(Node) error) error {
	if len(agents) == 0 || len(agents) > MaxAdditionalCollectors+1 || visit == nil {
		return ErrInvalid
	}
	return s.visitNodes(ctx, tailnetID, agents, "", "", visit)
}

func (s *Store) visitNodes(ctx context.Context, tailnetID string, agents []string, selected, node string, visit func(Node) error) error {
	query := `SELECT agent_id, instance_id, node_id, snapshot, received_ns,coalesce(session_id,'')
		FROM agents CROSS JOIN server_tailnet WHERE tailnet_id=?`
	args := []any{tailnetID}
	if len(agents) > 0 {
		query += " AND agent_id IN (?" + strings.Repeat(",?", len(agents)-1) + ")"
		for _, agent := range agents {
			args = append(args, agent)
		}
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY node_id,agent_id", args...)
	if err != nil {
		return fmt.Errorf("query nodes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var n Node
		var data []byte
		var ns sql.NullInt64
		if err := rows.Scan(&n.AgentID, &n.InstanceID, &n.NodeID, &data, &ns, &n.SessionID); err != nil {
			return fmt.Errorf("read node: %w", err)
		}
		if ns.Valid {
			received := time.Unix(0, ns.Int64).UTC()
			n.ReceivedAt = &received
			var saved storedSnapshot
			if err := json.Unmarshal(data, &saved); err != nil {
				return fmt.Errorf("decode stored snapshot: %w", err)
			}
			n.Snapshot = saved.NodeSnapshot
			if n.Snapshot != nil && protocol.ValidObserverVersion(saved.ClientVersion) {
				n.ClientVersion = saved.ClientVersion
				n.Queue = protocol.ReportedQueueHealth([]string{saved.Queue})
			}
			if selected != "" && n.AgentID != selected && n.NodeID != node && n.Snapshot != nil {
				peers := n.Snapshot.Peers
				n.Snapshot.Peers = nil
				for _, p := range peers {
					if p.PeerNodeID == node {
						n.Snapshot.Peers = []protocol.PeerLinkSample{p}
						break
					}
				}
			}
			if selected != "" && n.Snapshot != nil && n.Snapshot.Core != nil {
				// Retain only named selections for the projected edges. In
				// particular, do not keep a reverse source's counter maps,
				// passive observations or labels for unrelated destinations.
				core := n.Snapshot.Core
				var named map[string]protocol.CorePeer
				for _, edge := range n.Snapshot.Peers {
					peer := core.Peers[edge.PeerNodeID]
					if peer.RelayName == "" || peer.Selected != edge.PathType || !peer.Selected.ValidRelayName(peer.RelayName) {
						continue
					}
					if named == nil {
						named = make(map[string]protocol.CorePeer)
					}
					named[edge.PeerNodeID] = protocol.CorePeer{Selected: peer.Selected, RelayName: peer.RelayName}
				}
				core.Peers = named
			}
		}
		if err := visit(n); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate nodes: %w", err)
	}
	return nil
}
