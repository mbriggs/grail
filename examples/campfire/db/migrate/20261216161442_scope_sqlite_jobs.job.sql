-- From job (11)
-- NULL means application defaults, including for jobs already waiting.
ALTER TABLE grail_jobs_pending ADD COLUMN environment BLOB
 CHECK (environment IS NULL OR json_type(CAST(environment AS TEXT))='object');
ALTER TABLE grail_jobs_batches ADD COLUMN environment BLOB
 CHECK (environment IS NULL OR json_type(CAST(environment AS TEXT))='object');

---- create above / drop below ----

-- A parked job may be replayed. A drained batch can still owe callbacks.
CREATE TEMP TABLE grail_jobs_environment_guard (empty INTEGER CHECK (empty = 1));
INSERT INTO grail_jobs_environment_guard SELECT
 NOT EXISTS (SELECT 1 FROM grail_jobs_pending WHERE environment IS NOT NULL)
 AND NOT EXISTS (SELECT 1 FROM grail_jobs_batches WHERE environment IS NOT NULL AND finished_at IS NULL);
DROP TABLE grail_jobs_environment_guard;
ALTER TABLE grail_jobs_batches DROP COLUMN environment;
ALTER TABLE grail_jobs_pending DROP COLUMN environment;
