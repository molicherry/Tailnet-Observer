-- Optional, bounded, private Full evidence for the interval ending here.
-- Keep the v4 counter encoding and the original frame retention rules.
ALTER TABLE link_frames ADD COLUMN passive TEXT
    CHECK(passive IS NULL OR (core_source IS NOT NULL AND json_valid(passive) AND length(passive)<=262144));
PRAGMA user_version=5;
