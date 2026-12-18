-- From job (7)
CREATE TABLE grail_jobs_recurring_tasks (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 task_key TEXT NOT NULL UNIQUE,
 dynamic INTEGER NOT NULL CHECK (dynamic IN (0,1)),
 schedule TEXT NOT NULL,
 next_at INTEGER NOT NULL,
 queue TEXT NOT NULL,
 payload BLOB NOT NULL,
 priority INTEGER NOT NULL,
 key_digest BLOB,
 capacity INTEGER,
 duration_ms INTEGER,
 discard_conflict INTEGER
) STRICT;
CREATE INDEX grail_jobs_recurring_due ON grail_jobs_recurring_tasks(next_at);
-- Keep the occurrence after the job finishes or the task is removed.
CREATE TABLE grail_jobs_recurring_executions (
 task_key TEXT NOT NULL,
 run_at INTEGER NOT NULL,
 job_id INTEGER NOT NULL,
 PRIMARY KEY(task_key,run_at)
) STRICT, WITHOUT ROWID;
CREATE INDEX grail_jobs_recurring_age ON grail_jobs_recurring_executions(run_at);

---- create above / drop below ----

CREATE TEMP TABLE grail_jobs_recurring_guard (empty INTEGER CHECK (empty = 1));
INSERT INTO grail_jobs_recurring_guard SELECT
 NOT EXISTS (SELECT 1 FROM grail_jobs_recurring_tasks)
 AND NOT EXISTS (SELECT 1 FROM grail_jobs_recurring_executions);
DROP TABLE grail_jobs_recurring_guard;
DROP TABLE grail_jobs_recurring_executions;
DROP TABLE grail_jobs_recurring_tasks;
