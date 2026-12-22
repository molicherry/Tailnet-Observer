-- Server-only Lite history. No modifications to the v1 receipt or Web stores.
-- Identical sets of selected paths/idle states are shared across heartbeats.
CREATE TABLE link_states (
    digest BLOB PRIMARY KEY CHECK (length(digest) = 32),
    states TEXT NOT NULL CHECK (json_valid(states) AND length(states) <= 32768)
) WITHOUT ROWID;

CREATE TABLE link_frames (
    id INTEGER PRIMARY KEY,
    agent_id TEXT NOT NULL,
    namespace TEXT NOT NULL CHECK (length(namespace) = 64),
    session_id TEXT NOT NULL,
    sequence INTEGER NOT NULL,
    boot_id TEXT NOT NULL,
    captured_ns INTEGER NOT NULL,
    monotonic_ns INTEGER NOT NULL CHECK (monotonic_ns >= 0),
    gap_before INTEGER NOT NULL CHECK (gap_before IN (0,1)),
    state_digest BLOB REFERENCES link_states(digest),
    observed TEXT NOT NULL CHECK (json_valid(observed) AND length(observed) <= 32768),
    UNIQUE (agent_id, session_id, sequence),
    FOREIGN KEY (agent_id, session_id, sequence)
        REFERENCES batches(agent_id, session_id, sequence) ON DELETE CASCADE
);
CREATE INDEX link_window ON link_frames(agent_id, namespace, captured_ns);
CREATE INDEX link_expiry ON link_frames(captured_ns);
CREATE INDEX link_state_refs ON link_frames(state_digest);

CREATE TRIGGER release_link_states AFTER DELETE ON link_frames
WHEN OLD.state_digest IS NOT NULL
BEGIN
    DELETE FROM link_states WHERE digest=OLD.state_digest
        AND NOT EXISTS (SELECT 1 FROM link_frames WHERE state_digest=OLD.state_digest);
END;
PRAGMA user_version = 2;
