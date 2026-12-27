CREATE TABLE repositories (
    id TEXT PRIMARY KEY, identity TEXT NOT NULL UNIQUE, source TEXT NOT NULL,
    ref TEXT NOT NULL, models_json TEXT NOT NULL, enabled INTEGER NOT NULL CHECK(enabled IN (0,1)),
    created_at TEXT NOT NULL
);
CREATE TABLE plans (
    hash TEXT PRIMARY KEY, repository_id TEXT NOT NULL REFERENCES repositories(id),
    body_json TEXT NOT NULL, approved_at TEXT NOT NULL,
    UNIQUE(hash, repository_id)
);
CREATE TABLE jobs (
    id TEXT PRIMARY KEY, repository_id TEXT NOT NULL REFERENCES repositories(id),
    plan_hash TEXT NOT NULL, idempotency_key TEXT NOT NULL UNIQUE,
    base_sha TEXT NOT NULL, state TEXT NOT NULL CHECK(state IN
        ('queued','preparing','running','verifying','retry_wait','blocked','cancelling','cancelled','failed','completed')),
    reason TEXT NOT NULL, priority INTEGER NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
    scheduled_at TEXT NOT NULL, current_task INTEGER NOT NULL DEFAULT 0, checkpoint TEXT NOT NULL DEFAULT '',
    FOREIGN KEY(plan_hash, repository_id) REFERENCES plans(hash, repository_id),
    UNIQUE(id, repository_id)
);
CREATE INDEX jobs_queue ON jobs(state, priority DESC, scheduled_at, created_at);
CREATE TABLE job_events (
    id INTEGER PRIMARY KEY, job_id TEXT NOT NULL REFERENCES jobs(id),
    from_state TEXT NOT NULL, to_state TEXT NOT NULL, reason TEXT NOT NULL, occurred_at TEXT NOT NULL
);
CREATE TABLE leases (
    id INTEGER PRIMARY KEY, repository_id TEXT NOT NULL REFERENCES repositories(id),
    job_id TEXT NOT NULL, worker_id TEXT NOT NULL, generation INTEGER NOT NULL CHECK(generation>0),
    heartbeat_at TEXT NOT NULL, expires_at TEXT NOT NULL, released_at TEXT,
    FOREIGN KEY(job_id, repository_id) REFERENCES jobs(id, repository_id),
    UNIQUE(repository_id, generation)
);
CREATE UNIQUE INDEX one_active_repository_lease ON leases(repository_id) WHERE released_at IS NULL;
CREATE UNIQUE INDEX one_active_job_lease ON leases(job_id) WHERE released_at IS NULL;
CREATE TABLE attempts (
    id INTEGER PRIMARY KEY, job_id TEXT NOT NULL REFERENCES jobs(id), task_id TEXT NOT NULL,
    ordinal INTEGER NOT NULL CHECK(ordinal>0), model TEXT NOT NULL, started_at TEXT NOT NULL,
    ended_at TEXT, classification TEXT, usage_json TEXT, output_ref TEXT,
    UNIQUE(job_id, task_id, ordinal)
);
CREATE TABLE proofs (
    job_id TEXT PRIMARY KEY REFERENCES jobs(id), base_sha TEXT NOT NULL,
    result_sha TEXT NOT NULL, artifact_path TEXT NOT NULL, artifact_hash TEXT NOT NULL,
    checks_json TEXT NOT NULL, created_at TEXT NOT NULL
);
CREATE TRIGGER plans_immutable_update BEFORE UPDATE ON plans BEGIN SELECT RAISE(ABORT,'immutable plan'); END;
CREATE TRIGGER plans_immutable_delete BEFORE DELETE ON plans BEGIN SELECT RAISE(ABORT,'immutable plan'); END;
CREATE TRIGGER jobs_approval_immutable BEFORE UPDATE OF repository_id,plan_hash,idempotency_key,base_sha,priority ON jobs
BEGIN SELECT RAISE(ABORT,'immutable job approval'); END;
