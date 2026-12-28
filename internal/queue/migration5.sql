CREATE TABLE campaigns (
 id TEXT PRIMARY KEY, manifest_json TEXT NOT NULL, created_at TEXT NOT NULL,
 observed_seconds INTEGER NOT NULL DEFAULT 0, updated_at TEXT NOT NULL
);
CREATE TABLE campaign_projects (
 campaign_id TEXT NOT NULL REFERENCES campaigns(id),
 project_id TEXT NOT NULL, position INTEGER NOT NULL,
 job_id TEXT UNIQUE REFERENCES jobs(id), package_hash TEXT NOT NULL DEFAULT '',
 proof_hash TEXT NOT NULL DEFAULT '', receipt_hash TEXT NOT NULL DEFAULT '', result_sha TEXT NOT NULL DEFAULT '',
 error TEXT NOT NULL DEFAULT '', PRIMARY KEY(campaign_id,project_id)
);
CREATE TABLE lane_owners (
 lane TEXT PRIMARY KEY, worker_id TEXT NOT NULL REFERENCES workers(id)
);
