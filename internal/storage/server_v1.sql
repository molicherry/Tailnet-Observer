-- Server only. Never run against Manager state (PRD 8.7).
PRAGMA application_id = 0x544F5356; -- TOSV
CREATE TABLE server_tailnet (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    control_url TEXT NOT NULL,
    tailnet_id TEXT NOT NULL,
    bound_ns INTEGER NOT NULL
);

-- Exactly one immutable instance/node association per configured Agent.
-- Multiple collectors can observe a node. The node key and IPs can rotate.
CREATE TABLE agents (
    agent_id TEXT PRIMARY KEY NOT NULL,
    instance_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    registered_ns INTEGER NOT NULL,
    snapshot BLOB,
    session_id TEXT,
    last_sequence INTEGER,
    observed_ns INTEGER,
    received_ns INTEGER
);

-- A v1 snapshot-only retry can have a fresh sent_at but an old session ID.
-- Record transitions in the same transaction as publication.
CREATE TABLE retired_sessions (
    agent_id TEXT NOT NULL REFERENCES agents(agent_id),
    session_id TEXT NOT NULL,
    PRIMARY KEY (agent_id, session_id)
) WITHOUT ROWID;

CREATE TRIGGER retire_old_session AFTER UPDATE OF session_id ON agents
WHEN OLD.session_id IS NOT NULL AND OLD.session_id <> NEW.session_id
BEGIN
    INSERT INTO retired_sessions VALUES(OLD.agent_id, OLD.session_id);
END;

-- agent_id identifies one registered instance; no slash-delimited keys.
CREATE TABLE batches (
    agent_id TEXT NOT NULL REFERENCES agents(agent_id),
    session_id TEXT NOT NULL,
    sequence INTEGER NOT NULL,
    digest TEXT NOT NULL,
    sent_at TEXT NOT NULL,
    received_ns INTEGER NOT NULL,
    PRIMARY KEY (agent_id, session_id, sequence)
) WITHOUT ROWID;

CREATE TABLE events (
    agent_id TEXT NOT NULL REFERENCES agents(agent_id),
    session_id TEXT NOT NULL,
    sequence INTEGER NOT NULL,
    received_ns INTEGER NOT NULL,
    quarantined INTEGER NOT NULL,
    payload BLOB NOT NULL,
    PRIMARY KEY (agent_id, session_id, sequence)
) WITHOUT ROWID;
PRAGMA user_version = 1;
