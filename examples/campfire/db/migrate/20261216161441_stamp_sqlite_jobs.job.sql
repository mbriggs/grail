-- From job (10)
-- Existing rows may already hold lease deadlines or promotion times.
-- Leave their original schedule unknown until the next submission.
ALTER TABLE grail_jobs_pending ADD COLUMN enqueued_at INTEGER;
ALTER TABLE grail_jobs_pending ADD COLUMN scheduled_at INTEGER;

CREATE TRIGGER grail_jobs_submit AFTER INSERT ON grail_jobs_pending
 BEGIN
  UPDATE grail_jobs_pending SET enqueued_at=CAST(unixepoch('subsec')*1000 AS INTEGER),
   scheduled_at=new.available_at WHERE id=new.id;
 END;

-- Policy retries and cursor resumptions resolve a live claim and write
-- retry_counts (even when NULL). Release, promotion and manual replay
-- also change eligibility, but do not submit a new schedule.
CREATE TRIGGER grail_jobs_resubmit AFTER UPDATE OF retry_counts ON grail_jobs_pending
 WHEN old.token IS NOT NULL AND new.token IS NULL AND new.failed_at IS NULL
 BEGIN
  UPDATE grail_jobs_pending SET enqueued_at=CAST(unixepoch('subsec')*1000 AS INTEGER),
   scheduled_at=new.available_at WHERE id=new.id;
 END;

---- create above / drop below ----

DROP TRIGGER grail_jobs_resubmit;
DROP TRIGGER grail_jobs_submit;
ALTER TABLE grail_jobs_pending DROP COLUMN scheduled_at;
ALTER TABLE grail_jobs_pending DROP COLUMN enqueued_at;
