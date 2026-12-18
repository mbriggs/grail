-- From job (8)
CREATE TABLE grail_jobs_batches (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 description TEXT NOT NULL,
 metadata BLOB NOT NULL,
 callbacks BLOB NOT NULL,
 total INTEGER NOT NULL DEFAULT 0,
 pending INTEGER NOT NULL DEFAULT 0 CHECK (pending>=0),
 failed INTEGER NOT NULL DEFAULT 0 CHECK (pending+failed<=total),
 started_at INTEGER,
 finished_at INTEGER,
 retry_at INTEGER NOT NULL DEFAULT 0,
 callback_error TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE INDEX grail_jobs_drained ON grail_jobs_batches(retry_at,id)
 WHERE started_at IS NOT NULL AND finished_at IS NULL AND pending=0;
CREATE INDEX grail_jobs_finished ON grail_jobs_batches(finished_at) WHERE failed=0 AND finished_at IS NOT NULL;
ALTER TABLE grail_jobs_pending ADD COLUMN batch_id INTEGER REFERENCES grail_jobs_batches(id);
CREATE INDEX grail_jobs_members ON grail_jobs_pending(batch_id) WHERE batch_id IS NOT NULL;

-- Count before admission, which can delete a member on conflict.
CREATE TRIGGER grail_jobs_join_batch BEFORE INSERT ON grail_jobs_pending
 WHEN new.batch_id IS NOT NULL
 BEGIN
  UPDATE grail_jobs_batches SET total=total+1,pending=pending+1
   WHERE id=new.batch_id AND finished_at IS NULL;
  SELECT RAISE(ABORT,'batch already finished') WHERE changes()=0;
 END;
CREATE TRIGGER grail_jobs_complete_member AFTER DELETE ON grail_jobs_pending
 WHEN old.batch_id IS NOT NULL
 BEGIN
  UPDATE grail_jobs_batches SET pending=pending-1 WHERE id=old.batch_id;
 END;
-- Parked jobs have left their original batch, including on manual retry.
CREATE TRIGGER grail_jobs_fail_member AFTER UPDATE OF failed_at ON grail_jobs_pending
 WHEN old.batch_id IS NOT NULL AND new.failed_at IS NOT NULL
 BEGIN
  UPDATE grail_jobs_batches SET pending=pending-1,failed=failed+1 WHERE id=old.batch_id;
  UPDATE grail_jobs_pending SET batch_id=NULL WHERE id=new.id;
 END;

---- create above / drop below ----

CREATE TEMP TABLE grail_jobs_batch_guard (empty INTEGER CHECK (empty = 1));
INSERT INTO grail_jobs_batch_guard SELECT NOT EXISTS (SELECT 1 FROM grail_jobs_batches);
DROP TABLE grail_jobs_batch_guard;
DROP TRIGGER grail_jobs_fail_member;
DROP TRIGGER grail_jobs_complete_member;
DROP TRIGGER grail_jobs_join_batch;
DROP INDEX grail_jobs_members;
ALTER TABLE grail_jobs_pending DROP COLUMN batch_id;
DROP TABLE grail_jobs_batches;
