-- From job (12)
-- A registration identifies one run, even across rapid worker restarts.
CREATE TABLE grail_jobs_processes (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 supervisor TEXT NOT NULL,
 name TEXT NOT NULL,
 kind TEXT NOT NULL,
 hostname TEXT NOT NULL,
 pid INTEGER NOT NULL,
 concurrency INTEGER NOT NULL CHECK (concurrency > 0),
 active INTEGER NOT NULL DEFAULT 0 CHECK (active >= 0),
 started_at INTEGER NOT NULL,
 heartbeat_at INTEGER NOT NULL,
 expires_at INTEGER NOT NULL
) STRICT;
CREATE INDEX grail_jobs_expiring_processes ON grail_jobs_processes(expires_at);

---- create above / drop below ----

CREATE TEMP TABLE grail_jobs_process_guard (empty INTEGER CHECK (empty = 1));
INSERT INTO grail_jobs_process_guard SELECT NOT EXISTS (SELECT 1 FROM grail_jobs_processes);
DROP TABLE grail_jobs_process_guard;
DROP TABLE grail_jobs_processes;
