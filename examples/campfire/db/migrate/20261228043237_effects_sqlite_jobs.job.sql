-- From job (21)
-- One row for each call made with job.Once. It is written before the call, so a row
-- without finished_at is a call whose outcome nobody knows. Rows are never pruned:
-- without its row, a late retry would make the call again.
CREATE TABLE grail_jobs_effects (
 key TEXT PRIMARY KEY,
 attempt TEXT NOT NULL,
 queue TEXT NOT NULL,
 job_id INTEGER,
 started_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
 finished_at INTEGER
) STRICT, WITHOUT ROWID;
CREATE INDEX grail_jobs_effects_open ON grail_jobs_effects(started_at,key) WHERE finished_at IS NULL;

---- create above / drop below ----

-- Without its row, a late retry would make a call again.
CREATE TEMP TABLE grail_jobs_effects_guard (empty INTEGER CONSTRAINT archive_grail_jobs_effects_first CHECK (empty = 1));
INSERT INTO grail_jobs_effects_guard SELECT NOT EXISTS (SELECT 1 FROM grail_jobs_effects);
DROP TABLE grail_jobs_effects_guard;
DROP TABLE grail_jobs_effects;
