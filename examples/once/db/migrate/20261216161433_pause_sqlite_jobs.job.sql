-- From job (2)
CREATE TABLE grail_jobs_pauses (
 queue TEXT PRIMARY KEY
) STRICT, WITHOUT ROWID;

---- create above / drop below ----

-- Downgrading must never implicitly resume paused work.
CREATE TEMP TABLE grail_jobs_pause_guard (empty INTEGER CHECK (empty = 1));
INSERT INTO grail_jobs_pause_guard SELECT NOT EXISTS (SELECT 1 FROM grail_jobs_pauses);
DROP TABLE grail_jobs_pause_guard;
DROP TABLE grail_jobs_pauses;
