-- From job (22)
-- A worker drops a job that it takes after start_by, unless some of its steps are done.
ALTER TABLE grail_jobs_recurring_tasks ADD COLUMN start_within_ms INTEGER;
ALTER TABLE grail_jobs_pending ADD COLUMN start_by INTEGER;

-- Many jobs can be late after an outage, and each looks for its own unclear call.
CREATE INDEX grail_jobs_effects_job ON grail_jobs_effects(job_id) WHERE finished_at IS NULL;

---- create above / drop below ----

DROP INDEX grail_jobs_effects_job;
ALTER TABLE grail_jobs_pending DROP COLUMN start_by;
ALTER TABLE grail_jobs_recurring_tasks DROP COLUMN start_within_ms;
