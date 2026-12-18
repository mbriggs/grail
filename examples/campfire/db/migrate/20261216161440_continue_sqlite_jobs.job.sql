-- From job (9)
ALTER TABLE grail_jobs_pending ADD COLUMN continuation BLOB
 CHECK (continuation IS NULL OR json_type(CAST(continuation AS TEXT))='object');

---- create above / drop below ----

-- A parked job can still be retried from its saved cursor.
CREATE TEMP TABLE grail_jobs_continuation_guard (empty INTEGER CHECK (empty = 1));
INSERT INTO grail_jobs_continuation_guard SELECT NOT EXISTS (SELECT 1 FROM grail_jobs_pending WHERE continuation IS NOT NULL);
DROP TABLE grail_jobs_continuation_guard;
ALTER TABLE grail_jobs_pending DROP COLUMN continuation;
