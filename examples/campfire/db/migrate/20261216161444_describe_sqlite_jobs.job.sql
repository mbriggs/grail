-- From job (13)
ALTER TABLE grail_jobs_processes ADD COLUMN dispatcher TEXT
 CHECK (dispatcher IS NULL OR (kind='dispatcher' AND json_valid(dispatcher)));

---- create above / drop below ----

CREATE TEMP TABLE grail_jobs_dispatcher_guard (empty INTEGER CHECK (empty = 1));
INSERT INTO grail_jobs_dispatcher_guard SELECT NOT EXISTS (SELECT 1 FROM grail_jobs_processes WHERE dispatcher IS NOT NULL);
DROP TABLE grail_jobs_dispatcher_guard;
ALTER TABLE grail_jobs_processes DROP COLUMN dispatcher;
