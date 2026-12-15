-- From job (6)
-- NULL keeps ordinary jobs free of per-rule state.
ALTER TABLE grail_jobs_pending ADD COLUMN retry_counts TEXT
 CHECK (retry_counts IS NULL OR json_type(retry_counts)='object');

---- create above / drop below ----

-- Losing named counters would charge retries to the crash budget.
CREATE TEMP TABLE grail_jobs_retry_guard (empty INTEGER CHECK (empty = 1));
INSERT INTO grail_jobs_retry_guard SELECT NOT EXISTS (SELECT 1 FROM grail_jobs_pending WHERE retry_counts IS NOT NULL);
DROP TABLE grail_jobs_retry_guard;
ALTER TABLE grail_jobs_pending DROP COLUMN retry_counts;
