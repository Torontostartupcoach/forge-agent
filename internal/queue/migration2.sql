CREATE TABLE queue_settings (
    id INTEGER PRIMARY KEY CHECK(id=1), paused INTEGER NOT NULL CHECK(paused IN (0,1))
);
INSERT INTO queue_settings VALUES(1,0);
CREATE TABLE workers (
    id TEXT PRIMARY KEY, credential_hash TEXT NOT NULL, registered_at TEXT NOT NULL,
    retired_at TEXT
);
ALTER TABLE jobs ADD COLUMN attempt_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN error_class TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN started_at TEXT NOT NULL DEFAULT '';
CREATE INDEX leases_expiry ON leases(expires_at) WHERE released_at IS NULL;
