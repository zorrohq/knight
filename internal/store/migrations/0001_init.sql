CREATE TABLE jobs (
  id TEXT PRIMARY KEY, trace_id TEXT NOT NULL, repo TEXT NOT NULL,
  issue_number INTEGER NOT NULL DEFAULT 0, issue_id TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL, event_key TEXT NOT NULL DEFAULT '',
  instructions TEXT NOT NULL, issue_context TEXT NOT NULL DEFAULT '',
  comment_id INTEGER NOT NULL DEFAULT 0, author TEXT NOT NULL DEFAULT '',
  mode TEXT NOT NULL DEFAULT '', plan_context TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'pending',
  attempts INTEGER NOT NULL DEFAULT 0, max_attempts INTEGER NOT NULL DEFAULT 2,
  last_error TEXT NOT NULL DEFAULT '', branch TEXT NOT NULL DEFAULT '',
  base_branch TEXT NOT NULL DEFAULT '', pr_url TEXT NOT NULL DEFAULT '',
  commit_sha TEXT NOT NULL DEFAULT '', iterations INTEGER NOT NULL DEFAULT 0,
  final_message TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL, started_at INTEGER NOT NULL DEFAULT 0,
  finished_at INTEGER NOT NULL DEFAULT 0, updated_at INTEGER NOT NULL
);
CREATE INDEX idx_jobs_status_created ON jobs(status, created_at);
CREATE INDEX idx_jobs_repo ON jobs(repo, created_at DESC);

CREATE TABLE job_events (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  job_id TEXT NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
  ts INTEGER NOT NULL, stage TEXT NOT NULL, message TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_job_events_job ON job_events(job_id, id);

CREATE TABLE seen_events (
  key TEXT PRIMARY KEY, repo TEXT NOT NULL, created_at INTEGER NOT NULL
);

CREATE TABLE poll_state (
  repo TEXT NOT NULL, stream TEXT NOT NULL,          -- stream: issues|comments|review_comments
  etag TEXT NOT NULL DEFAULT '', cursor TEXT NOT NULL DEFAULT '', -- cursor: RFC3339 "since"
  PRIMARY KEY (repo, stream)
);

CREATE TABLE branches (
  repository TEXT NOT NULL, issue_id TEXT NOT NULL,
  base_branch TEXT NOT NULL DEFAULT '', agent_branch TEXT NOT NULL,
  pr_number INTEGER NOT NULL DEFAULT 0, pr_url TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'open',  -- open|pushed|pending_confirmation|merged|closed|failed
  plan_text TEXT NOT NULL DEFAULT '', updated_at INTEGER NOT NULL,
  PRIMARY KEY (repository, issue_id, agent_branch)
);

CREATE TABLE sessions (
  issue_id TEXT PRIMARY KEY, file_name TEXT NOT NULL, updated_at INTEGER NOT NULL
);
