-- Private server sidecar. Neither credentials nor relay addresses are stored.
PRAGMA application_id=0x544F5255;
PRAGMA user_version=1;
CREATE TABLE relay_scope (
    id INTEGER PRIMARY KEY CHECK (id=1),
    scope TEXT NOT NULL CHECK(length(scope)=64)
);
CREATE TABLE relay_sources (
    node TEXT NOT NULL,
    revision TEXT NOT NULL,
    seen INTEGER NOT NULL,
    epoch INTEGER NOT NULL,
    active INTEGER NOT NULL CHECK(active IN (0,1)),
    inbound INTEGER NOT NULL,
    outbound INTEGER NOT NULL,
    received INTEGER NOT NULL,
    sent INTEGER NOT NULL,
    version INTEGER NOT NULL DEFAULT 0,
    limit_gib INTEGER NOT NULL DEFAULT 0,
    direction TEXT NOT NULL DEFAULT 'out',
    cycle_day INTEGER NOT NULL DEFAULT 1,
    offset_minutes INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (node,revision)
) WITHOUT ROWID;
CREATE TABLE relay_slots (
    node TEXT NOT NULL,
    revision TEXT NOT NULL,
    slot INTEGER NOT NULL,
    inbound INTEGER NOT NULL CHECK(typeof(inbound)='integer' AND inbound >= 0),
    outbound INTEGER NOT NULL CHECK(typeof(outbound)='integer' AND outbound >= 0),
    covered INTEGER NOT NULL CHECK(covered BETWEEN 0 AND 990),
    gaps INTEGER NOT NULL CHECK(gaps>=0),
    resets INTEGER NOT NULL CHECK(resets>=0),
    PRIMARY KEY(node,revision,slot),
    FOREIGN KEY(node,revision) REFERENCES relay_sources(node,revision) ON DELETE CASCADE
) WITHOUT ROWID;
CREATE INDEX relay_expiry ON relay_slots(slot);
