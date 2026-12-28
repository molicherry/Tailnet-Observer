package lite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const (
	probeSlots    = 2
	probeCooldown = 5 * time.Minute
	probeTimeout  = 3 * time.Second
	probeLease    = ingest.ProbeAttempts*probeTimeout + time.Second
)

func ProbeScope(ns protocol.NamespaceBinding) [32]byte {
	return sha256.Sum256([]byte("observer/embedded/probes/v1\x00" + ns.TailnetID + "\x00" + ns.LocalNodeID))
}

// A change of collector, destination or subscription must not buy another
// hour of probes. This ledger contains no report, address or credential.
func openProbeLedger(ctx context.Context, path string, scope [32]byte) (*sql.DB, error) {
	// A busy ledger may suppress optional probes but must not delay delivery
	// by a full SQLite lock timeout for each peer in the sample.
	db, err := openLocalDB(ctx, path, 250*time.Millisecond)
	if err != nil {
		return nil, err
	}
	err = localWrite(ctx, db, func(tx *sql.Tx) error {
		var version, app, n int
		if tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version) != nil || tx.QueryRowContext(ctx, "PRAGMA application_id").Scan(&app) != nil {
			return errTarget
		}
		if version == 0 && app == 0 {
			if tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&n) != nil || n != 0 {
				return errTarget
			}
			if _, err := tx.ExecContext(ctx, `
				CREATE TABLE scope (id INTEGER PRIMARY KEY CHECK(id=1), binding BLOB NOT NULL CHECK(length(binding)=32));
				CREATE TABLE sessions (id INTEGER PRIMARY KEY, started INTEGER NOT NULL, active_until INTEGER NOT NULL,
					peer BLOB NOT NULL CHECK(length(peer)=32), reason TEXT NOT NULL
					CHECK(reason IN ('direct_to_derp','high_rtt','focus')));
				PRAGMA application_id=0x544F5042;
				PRAGMA user_version=1;`); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "INSERT INTO scope VALUES(1,?)", scope[:])
			return err
		}
		var actual []byte
		if version != 1 || app != 0x544F5042 || tx.QueryRowContext(ctx, "SELECT binding FROM scope WHERE id=1").Scan(&actual) != nil || !bytes.Equal(actual, scope[:]) {
			return errTarget
		}
		return nil
	})
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return db, nil
}

// Immediate transactions serialize both local and concurrent process owners.
// A crash costs a session and reserves its slots until the bounded timeout.
func reserveProbe(ctx context.Context, db *sql.DB, scope [32]byte, peer, reason string, now time.Time) (int, error) {
	return reserveProbes(ctx, db, scope, []string{peer}, reason, now)
}

// ErrProbeBudget distinguishes a cooldown, clock regression or exhausted
// quota from an unavailable ledger. Neither condition permits a dial.
var ErrProbeBudget = errors.New("local probe budget unavailable")

// ReserveLocalSurvey commits all locally approved candidates together to the
// same ledger used by focus echoes. The deadline starts BEFORE acquiring the
// write lock. Retrying an interrupted task cannot extend its original lease.
func ReserveLocalSurvey(ctx context.Context, path string, ns protocol.NamespaceBinding, peers []string) (time.Time, error) {
	if ctx.Err() != nil || path == "" || ns.Validate() != nil || !ingest.ValidID(ns.TailnetID) ||
		!ingest.ValidID(ns.LocalNodeID) || !ingest.ValidID(ns.ServerNodeID) ||
		len(peers) == 0 || len(peers) > probeSlots ||
		!ValidDiagnosticTargets(ns.LocalNodeID, ns.ServerNodeID, peers, time.Minute) {
		return time.Time{}, errTarget
	}
	scope := ProbeScope(ns)
	db, err := openProbeLedger(ctx, path, scope)
	if err != nil {
		return time.Time{}, err
	}
	started := time.Now()
	used, err := reserveProbes(ctx, db, scope, peers, ingest.ProbeReasonFocus, started)
	if err = errors.Join(err, db.Close(), ctx.Err()); err != nil {
		return time.Time{}, err
	}
	if used == 0 {
		return time.Time{}, ErrProbeBudget
	}
	return started.Add(probeLease - time.Second), nil
}

func reserveProbes(ctx context.Context, db *sql.DB, scope [32]byte, peers []string, reason string, now time.Time) (int, error) {
	if len(peers) < 1 || len(peers) > probeSlots {
		return 0, errTarget
	}
	var keys [probeSlots][32]byte
	for i, peer := range peers {
		keys[i] = sha256.Sum256(append(scope[:], peer...))
		if i > 0 && keys[i] == keys[0] {
			return 0, errTarget
		}
	}
	used := 0
	err := localWrite(ctx, db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE started<=?", now.Add(-time.Hour).UnixNano()); err != nil {
			return err
		}
		var count, busy int
		var future bool
		if err := tx.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER (WHERE active_until>?1),
			count(*) FILTER (WHERE started>?1)>0 FROM sessions`, now.UnixNano()).Scan(&count, &busy, &future); err != nil {
			return err
		}
		if count+len(peers) > ingest.ProbeHourlyLimit || busy+len(peers) > probeSlots || future {
			return nil
		}
		for i := range peers {
			var recent bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sessions WHERE peer=? AND started>?)",
				keys[i][:], now.Add(-probeCooldown).UnixNano()).Scan(&recent); err != nil {
				return err
			}
			if recent {
				return nil
			}
		}
		for i := range peers {
			if _, err := tx.ExecContext(ctx, "INSERT INTO sessions(started,active_until,peer,reason) VALUES(?,?,?,?)",
				now.UnixNano(), now.Add(probeLease).UnixNano(), keys[i][:], reason); err != nil {
				return err
			}
		}
		used = count + len(peers)
		return nil
	})
	if err != nil {
		return 0, err
	}
	return used, nil
}
