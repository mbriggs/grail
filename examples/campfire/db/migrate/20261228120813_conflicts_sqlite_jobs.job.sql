-- From job (24)
-- discard_conflict is now 0 to keep the job, 1 to drop it without a free place, and
-- 2 to drop it while another one waits to start.
ALTER TABLE grail_jobs_pending ADD COLUMN claimed_at INTEGER; -- The first claim ever. attempts can go back to 0.

-- A job that has run may have done part of its work, so its key no longer drops it. Which
-- stored jobs have run can't be told, since a wait or a shutdown takes the attempt back.
UPDATE grail_jobs_pending SET claimed_at=CAST(unixepoch('subsec')*1000 AS INTEGER),
 discard_conflict=0
 WHERE key_digest IS NOT NULL;

CREATE TRIGGER grail_jobs_mark_claimed AFTER UPDATE OF token ON grail_jobs_pending
 WHEN new.token IS NOT NULL AND old.claimed_at IS NULL
 BEGIN
  UPDATE grail_jobs_pending SET claimed_at=CAST(unixepoch('subsec')*1000 AS INTEGER),
   discard_conflict=CASE WHEN key_digest IS NOT NULL THEN 0 END WHERE id=new.id;
 END;

DROP TRIGGER grail_jobs_register;
CREATE TRIGGER grail_jobs_register AFTER INSERT ON grail_jobs_pending
 WHEN new.key_digest IS NOT NULL
 BEGIN
  -- Only a job that is sure to start after this transaction can stand for the new one.
  -- A clear that began earlier must leave that job, which is now newer work.
  -- The plus signs make SQLite look the key up instead of walking the queue.
  -- Go refuses a time or a start limit here, but a hook can add one to a recurring task.
  -- Then keep the job.
  UPDATE grail_jobs_pending SET readmitted=coalesce((SELECT generation FROM grail_jobs_clears),0)
   WHERE new.discard_conflict=2 AND new.start_by IS NULL
    AND new.available_at<=CAST(unixepoch('subsec')*1000 AS INTEGER)
    AND id=(SELECT id FROM grail_jobs_pending WHERE key_digest=new.key_digest AND id<>new.id
     AND +queue=new.queue AND +admission IN ('ready','blocked') AND token IS NULL AND claimed_at IS NULL
     AND failed_at IS NULL AND start_by IS NULL
     AND available_at<=CAST(unixepoch('subsec')*1000 AS INTEGER) LIMIT 1);
  DELETE FROM grail_jobs_pending WHERE changes()=1 AND id=new.id;
  -- Siblings share one capacity. Probe one indexed row and skip the
  -- group update entirely when the incoming limit has not changed.
  UPDATE grail_jobs_pending SET capacity=new.capacity
   WHERE key_digest=CASE WHEN new.capacity<>(
    SELECT capacity FROM grail_jobs_pending WHERE key_digest=new.key_digest AND id<>new.id LIMIT 1
   ) THEN new.key_digest END AND id<>new.id;
  UPDATE grail_jobs_pending SET admission=CASE WHEN new.available_at<=CAST(unixepoch('subsec')*1000 AS INTEGER)
   THEN 'admit' ELSE 'scheduled' END WHERE id=new.id;
 END;

---- create above / drop below ----

DROP TRIGGER grail_jobs_register;
CREATE TRIGGER grail_jobs_register AFTER INSERT ON grail_jobs_pending
 WHEN new.key_digest IS NOT NULL
 BEGIN
  -- Siblings share one capacity. Probe one indexed row and skip the
  -- group update entirely when the incoming limit has not changed.
  UPDATE grail_jobs_pending SET capacity=new.capacity
   WHERE key_digest=CASE WHEN new.capacity<>(
    SELECT capacity FROM grail_jobs_pending WHERE key_digest=new.key_digest AND id<>new.id LIMIT 1
   ) THEN new.key_digest END AND id<>new.id;
  UPDATE grail_jobs_pending SET admission=CASE WHEN new.available_at<=CAST(unixepoch('subsec')*1000 AS INTEGER)
   THEN 'admit' ELSE 'scheduled' END WHERE id=new.id;
 END;

DROP TRIGGER grail_jobs_mark_claimed;
UPDATE grail_jobs_pending SET discard_conflict=0 WHERE discard_conflict=2;
ALTER TABLE grail_jobs_pending DROP COLUMN claimed_at;
UPDATE grail_jobs_recurring_tasks SET discard_conflict=0 WHERE discard_conflict=2;
