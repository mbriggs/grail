-- Keep the queue identity across lease expiry and retries. Existing runs
-- without a known owner still use the normal stall timeout.
ALTER TABLE import_runs ADD COLUMN job_id INTEGER NOT NULL DEFAULT 0;

---- create above / drop below ----

ALTER TABLE import_runs DROP COLUMN job_id;
