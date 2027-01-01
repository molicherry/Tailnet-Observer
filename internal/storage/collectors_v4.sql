-- The paired Lite credential used to live only in the listener configuration.
-- Pin the imported ID even after revocation. Never infer it from a display name.
ALTER TABLE target ADD COLUMN paired_agent TEXT REFERENCES grants(agent);
ALTER TABLE grants ADD COLUMN mode_slot TEXT GENERATED ALWAYS AS (
    CASE WHEN length(agent)=35 AND substr(agent,1,3) IN ('fc-', 'ec-')
        AND substr(agent,4) NOT GLOB '*[^0-9a-f]*'
        THEN substr(agent,1,3) ELSE 'lc-' END
) VIRTUAL;
DROP INDEX active_node;
DROP INDEX pending_node;
CREATE UNIQUE INDEX active_node ON grants(node,mode_slot) WHERE state='active';
CREATE UNIQUE INDEX pending_node ON grants(node,mode_slot) WHERE state='pending';
PRAGMA user_version=4;
