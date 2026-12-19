-- Authorization data only. No bootstrap or machine bearer is stored.
CREATE TABLE embedded_invitations (
    id TEXT PRIMARY KEY NOT NULL,
    node TEXT NOT NULL,
    proof BLOB UNIQUE NOT NULL CHECK(length(proof)=32),
    issued INTEGER NOT NULL,
    expires INTEGER NOT NULL CHECK(expires>issued),
    cancelled INTEGER,
    claimed INTEGER,
    agent TEXT UNIQUE REFERENCES grants(agent),
    CHECK((claimed IS NULL)=(agent IS NULL)),
    CHECK(claimed IS NULL OR cancelled IS NULL)
);
CREATE INDEX invitation_expiry ON embedded_invitations(expires)
    WHERE claimed IS NULL AND cancelled IS NULL;
PRAGMA user_version=3;
