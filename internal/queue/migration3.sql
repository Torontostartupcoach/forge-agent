CREATE TABLE task_evidence (
    job_id TEXT NOT NULL REFERENCES jobs(id), task_id TEXT NOT NULL, ordinal INTEGER NOT NULL,
    generation INTEGER NOT NULL, evidence_hash TEXT NOT NULL,
    commit_sha TEXT NOT NULL DEFAULT '', pack_hash TEXT NOT NULL DEFAULT '', diff_hash TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    PRIMARY KEY(job_id,task_id,ordinal),
    FOREIGN KEY(job_id,task_id,ordinal) REFERENCES attempts(job_id,task_id,ordinal)
);
CREATE UNIQUE INDEX one_verified_checkpoint ON task_evidence(job_id,task_id) WHERE commit_sha!='';
