-- From job (1)
CREATE TABLE grail_jobs_pending (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 queue TEXT NOT NULL,
 payload BLOB NOT NULL,
 available_at INTEGER NOT NULL DEFAULT 0,
 attempts INTEGER NOT NULL DEFAULT 0,
 failed_at INTEGER,
 failures INTEGER NOT NULL DEFAULT 0,
 last_error TEXT,
 token TEXT
) STRICT;
CREATE INDEX grail_jobs_ready ON grail_jobs_pending(queue, available_at, id) WHERE failed_at IS NULL;
CREATE INDEX grail_jobs_oldest ON grail_jobs_pending(queue, id) WHERE failed_at IS NULL;

---- create above / drop below ----

-- Never silently discard leased, scheduled or failed jobs on rollback.
CREATE TEMP TABLE grail_jobs_rollback_guard (empty INTEGER CHECK (empty = 1));
INSERT INTO grail_jobs_rollback_guard SELECT NOT EXISTS (SELECT 1 FROM grail_jobs_pending);
DROP TABLE grail_jobs_rollback_guard;
DROP TABLE grail_jobs_pending;
