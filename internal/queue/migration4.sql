CREATE TABLE model_requests (
 id INTEGER PRIMARY KEY, job_id TEXT NOT NULL, task_id TEXT NOT NULL, ordinal INTEGER NOT NULL,
 generation INTEGER NOT NULL, model TEXT NOT NULL, price_source TEXT NOT NULL,
 reserved_tokens INTEGER NOT NULL, reserved_spend INTEGER NOT NULL,
 state TEXT NOT NULL CHECK(state IN ('pending','complete','rejected','unused','unknown','over_budget')),
 input_tokens INTEGER, output_tokens INTEGER, spend_micros INTEGER,
 started_at TEXT NOT NULL, ended_at TEXT,
 FOREIGN KEY(job_id,task_id,ordinal) REFERENCES attempts(job_id,task_id,ordinal)
);
CREATE INDEX model_requests_job ON model_requests(job_id);
