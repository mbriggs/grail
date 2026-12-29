-- From job (25)
ALTER TABLE grail_jobs_pending ADD COLUMN started_at INTEGER; -- The current attempt's claim.

-- A renewed claim keeps its token, so the time stays. The trigger covers older workers too.
DROP TRIGGER grail_jobs_mark_claimed;
CREATE TRIGGER grail_jobs_mark_claimed AFTER UPDATE OF token ON grail_jobs_pending
 WHEN new.token IS NOT NULL AND new.token IS NOT old.token
 BEGIN
  UPDATE grail_jobs_pending SET started_at=CAST(unixepoch('subsec')*1000 AS INTEGER),
   claimed_at=coalesce(claimed_at,CAST(unixepoch('subsec')*1000 AS INTEGER)),
   discard_conflict=CASE WHEN old.claimed_at IS NOT NULL THEN discard_conflict
    WHEN key_digest IS NOT NULL THEN 0 END WHERE id=new.id;
 END;

DROP TRIGGER grail_jobs_release;
-- A release can leave enough older reservations to fill the reduced limit.
CREATE TRIGGER grail_jobs_release AFTER UPDATE OF reserved_until ON grail_jobs_pending
 WHEN old.reserved_until IS NOT NULL AND new.reserved_until IS NULL
  AND (SELECT count(*) FROM grail_jobs_pending WHERE key_digest=old.key_digest
       AND reserved_until IS NOT NULL)<old.capacity
 BEGIN
  UPDATE grail_jobs_pending SET admission='ready',
   -- If nobody started the last job, as in a paused queue, the next one of that queue could
   -- have started since then too, so its waiting time doesn't begin again.
   available_at=CASE WHEN old.token IS NULL AND queue=old.queue
    THEN min(max(old.available_at,available_at),CAST(unixepoch('subsec')*1000 AS INTEGER))
    ELSE CAST(unixepoch('subsec')*1000 AS INTEGER) END,
   reserved_until=CAST(unixepoch('subsec')*1000 AS INTEGER)+duration_ms,
   readmitted=coalesce((SELECT generation FROM grail_jobs_clears),0)
   WHERE id=(SELECT id FROM grail_jobs_pending WHERE key_digest=old.key_digest AND admission='blocked'
    AND id<>old.id ORDER BY priority,id LIMIT 1);
 END;

---- create above / drop below ----

DROP TRIGGER grail_jobs_release;
-- A release can leave enough older reservations to fill the reduced limit.
CREATE TRIGGER grail_jobs_release AFTER UPDATE OF reserved_until ON grail_jobs_pending
 WHEN old.reserved_until IS NOT NULL AND new.reserved_until IS NULL
  AND (SELECT count(*) FROM grail_jobs_pending WHERE key_digest=old.key_digest
       AND reserved_until IS NOT NULL)<old.capacity
 BEGIN
  UPDATE grail_jobs_pending SET admission='ready',available_at=CAST(unixepoch('subsec')*1000 AS INTEGER),
   reserved_until=CAST(unixepoch('subsec')*1000 AS INTEGER)+duration_ms,
   readmitted=coalesce((SELECT generation FROM grail_jobs_clears),0)
   WHERE id=(SELECT id FROM grail_jobs_pending WHERE key_digest=old.key_digest AND admission='blocked'
    AND id<>old.id ORDER BY priority,id LIMIT 1);
 END;

DROP TRIGGER grail_jobs_mark_claimed;
CREATE TRIGGER grail_jobs_mark_claimed AFTER UPDATE OF token ON grail_jobs_pending
 WHEN new.token IS NOT NULL AND old.claimed_at IS NULL
 BEGIN
  UPDATE grail_jobs_pending SET claimed_at=CAST(unixepoch('subsec')*1000 AS INTEGER),
   discard_conflict=CASE WHEN key_digest IS NOT NULL THEN 0 END WHERE id=new.id;
 END;

ALTER TABLE grail_jobs_pending DROP COLUMN started_at;
