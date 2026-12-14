-- Each source/hour has one pending rebuild. A new frame invalidates the
-- generation even when another worker is finishing a previous read.
CREATE TABLE link_pending (
    revision INTEGER PRIMARY KEY AUTOINCREMENT,
    agent_id TEXT NOT NULL,
    namespace TEXT NOT NULL CHECK(length(namespace)=64),
    hour_s INTEGER NOT NULL CHECK(hour_s % 3600 = 0),
    UNIQUE(agent_id, namespace, hour_s)
);
CREATE INDEX pending_oldest ON link_pending(hour_s,revision);

-- One sparse map per source per hour. Minute runs are dropped independently.
CREATE TABLE link_rollups (
    agent_id TEXT NOT NULL,
    namespace TEXT NOT NULL CHECK(length(namespace)=64),
    hour_s INTEGER NOT NULL CHECK(hour_s % 3600 = 0),
    revision INTEGER NOT NULL,
    summary TEXT NOT NULL CHECK(json_valid(summary)),
    minutes TEXT CHECK(minutes IS NULL OR json_valid(minutes)),
    PRIMARY KEY(agent_id, namespace, hour_s)
) WITHOUT ROWID;
CREATE INDEX rollup_expiry ON link_rollups(hour_s);
CREATE INDEX rollup_detail_expiry ON link_rollups(hour_s) WHERE minutes IS NOT NULL;

-- Backfill only retained hours. No inference from registered peer lists.
INSERT INTO link_pending(agent_id,namespace,hour_s)
SELECT DISTINCT agent_id,namespace,(captured_ns / 3600000000000) * 3600
FROM link_frames;
PRAGMA user_version=3;
