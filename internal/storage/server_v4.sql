-- Backwards-compatible rows for Lite have no core and count one sequence.
ALTER TABLE batches ADD COLUMN first_sequence INTEGER
    CHECK(first_sequence IS NULL OR first_sequence BETWEEN 1 AND sequence);
-- A change can be observed before the end of a query but collected after it.
-- Legacy events don't participate in the private Full timeline.
ALTER TABLE events ADD COLUMN core_observed_ns INTEGER;
ALTER TABLE link_frames ADD COLUMN event_count INTEGER NOT NULL DEFAULT 0
    CHECK(event_count BETWEEN 0 AND 100);
ALTER TABLE link_frames ADD COLUMN core_source TEXT;
ALTER TABLE link_frames ADD COLUMN core_counters TEXT
    CHECK(core_counters IS NULL OR (json_valid(core_counters) AND length(core_counters)<=262144));
ALTER TABLE link_frames ADD COLUMN event_gap INTEGER NOT NULL DEFAULT 0 CHECK(event_gap IN (0,1));

-- An event belongs to exactly one immutable Full frame. Batch receipts
-- survive expiry so an old replay cannot republish a retired snapshot.
CREATE TRIGGER release_full_events AFTER DELETE ON link_frames
WHEN OLD.event_count > 0 AND OLD.core_source IS NOT NULL
BEGIN
    DELETE FROM events WHERE agent_id=OLD.agent_id AND session_id=OLD.session_id
        AND sequence BETWEEN OLD.sequence-OLD.event_count+1 AND OLD.sequence;
END;
PRAGMA user_version=4;
