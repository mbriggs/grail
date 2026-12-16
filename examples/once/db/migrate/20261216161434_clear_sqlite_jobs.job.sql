-- From job (3)
-- A release or retry can reuse both job ID and millisecond eligibility.
-- Stamp it with the latest clear so older pages leave it alone.
ALTER TABLE grail_jobs_pending ADD COLUMN readmitted INTEGER NOT NULL DEFAULT 0;
CREATE TABLE grail_jobs_clears (
 singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
 generation INTEGER NOT NULL
) STRICT;
CREATE TRIGGER grail_jobs_readmit AFTER UPDATE OF token, failed_at ON grail_jobs_pending
 WHEN (old.token IS NOT NULL OR old.failed_at IS NOT NULL)
 AND new.token IS NULL AND new.failed_at IS NULL
 BEGIN
  UPDATE grail_jobs_pending SET readmitted=coalesce(
    (SELECT generation FROM grail_jobs_clears WHERE singleton=1),0)
  WHERE id=new.id;
 END;

---- create above / drop below ----

DROP TRIGGER grail_jobs_readmit;
DROP TABLE grail_jobs_clears;
ALTER TABLE grail_jobs_pending DROP COLUMN readmitted;
