-- A job lost its turn if nobody started it in time, or if its worker died. It keeps its
-- available_at, so that the queue's waiting time goes on while another job has the turn.
ALTER TABLE grail_jobs_pending ADD COLUMN lost_turn INTEGER NOT NULL DEFAULT 0;
CREATE INDEX grail_jobs_lost_turns ON grail_jobs_pending(key_digest) WHERE lost_turn=1;

DROP TRIGGER grail_jobs_mark_claimed;
DROP TRIGGER grail_jobs_admit;
DROP TRIGGER grail_jobs_release;
DROP TRIGGER grail_jobs_finish;
CREATE TRIGGER grail_jobs_mark_claimed AFTER UPDATE OF token ON grail_jobs_pending
 WHEN new.token IS NOT NULL AND new.token IS NOT old.token
 BEGIN
  -- A claim shows that workers are here, so what waited before is over.
  UPDATE grail_jobs_pending SET lost_turn=0 WHERE key_digest=new.key_digest AND lost_turn=1;
  UPDATE grail_jobs_pending SET started_at=CAST(unixepoch('subsec')*1000 AS INTEGER),
   claimed_at=coalesce(claimed_at,CAST(unixepoch('subsec')*1000 AS INTEGER)),
   discard_conflict=CASE WHEN old.claimed_at IS NOT NULL THEN discard_conflict
    WHEN key_digest IS NOT NULL THEN 0 END WHERE id=new.id;
 END;

CREATE TRIGGER grail_jobs_admit AFTER UPDATE OF admission ON grail_jobs_pending
 WHEN new.admission='admit'
 BEGIN
  -- On an increase, the new arrival and older blocked jobs compete for
  -- every available reservation in priority order. Keep the arrival's
  -- scheduled time and stamp previously blocked jobs at promotion.
  UPDATE grail_jobs_pending SET admission='ready',
   available_at=CASE WHEN id=new.id THEN available_at
    WHEN lost_turn=1 THEN min(available_at,CAST(unixepoch('subsec')*1000 AS INTEGER)) ELSE CAST(unixepoch('subsec')*1000 AS INTEGER) END,
   reserved_until=CAST(unixepoch('subsec')*1000 AS INTEGER)+duration_ms,lost_turn=0,
   readmitted=coalesce((SELECT generation FROM grail_jobs_clears),0)
   WHERE id IN (SELECT id FROM (
    SELECT id,priority FROM grail_jobs_pending WHERE key_digest=new.key_digest AND admission='blocked'
    UNION ALL SELECT new.id,new.priority
    ORDER BY priority,id LIMIT max(0,new.capacity-(SELECT count(*) FROM grail_jobs_pending
     WHERE key_digest=new.key_digest AND reserved_until IS NOT NULL))));
  UPDATE grail_jobs_pending SET admission='blocked' WHERE id=new.id AND admission='admit';
  UPDATE grail_jobs_pending SET admission='blocked',token=NULL,reserved_until=NULL
   WHERE id=(SELECT id FROM grail_jobs_pending WHERE key_digest=new.key_digest AND reserved_until IS NOT NULL
    AND CASE WHEN token IS NULL THEN reserved_until ELSE available_at END<=CAST(unixepoch('subsec')*1000 AS INTEGER)
    ORDER BY reserved_until LIMIT 1)
   AND EXISTS(SELECT 1 FROM grail_jobs_pending WHERE id=new.id AND admission='blocked');
  DELETE FROM grail_jobs_pending WHERE id=new.id AND admission='blocked' AND discard_conflict=1;
 END;

-- A release can leave enough older reservations to fill the reduced limit.
CREATE TRIGGER grail_jobs_release AFTER UPDATE OF reserved_until ON grail_jobs_pending
 WHEN old.reserved_until IS NOT NULL AND new.reserved_until IS NULL
 BEGIN
  UPDATE grail_jobs_pending SET lost_turn=1 WHERE id=new.id AND new.admission='blocked';
  UPDATE grail_jobs_pending SET admission='ready',
   available_at=CASE WHEN lost_turn=1 THEN min(available_at,CAST(unixepoch('subsec')*1000 AS INTEGER)) ELSE CAST(unixepoch('subsec')*1000 AS INTEGER) END,
   reserved_until=CAST(unixepoch('subsec')*1000 AS INTEGER)+duration_ms,lost_turn=0,
   readmitted=coalesce((SELECT generation FROM grail_jobs_clears),0)
   WHERE id=(SELECT id FROM grail_jobs_pending WHERE key_digest=old.key_digest AND admission='blocked'
    AND id<>old.id ORDER BY priority,id LIMIT 1)
   AND (SELECT count(*) FROM grail_jobs_pending WHERE key_digest=old.key_digest
    AND reserved_until IS NOT NULL)<old.capacity;
 END;

CREATE TRIGGER grail_jobs_finish AFTER DELETE ON grail_jobs_pending
 WHEN old.reserved_until IS NOT NULL
  AND (SELECT count(*) FROM grail_jobs_pending WHERE key_digest=old.key_digest
       AND reserved_until IS NOT NULL)<old.capacity
 BEGIN
  UPDATE grail_jobs_pending SET admission='ready',
   available_at=CASE WHEN lost_turn=1 THEN min(available_at,CAST(unixepoch('subsec')*1000 AS INTEGER)) ELSE CAST(unixepoch('subsec')*1000 AS INTEGER) END,
   reserved_until=CAST(unixepoch('subsec')*1000 AS INTEGER)+duration_ms,lost_turn=0,
   readmitted=coalesce((SELECT generation FROM grail_jobs_clears),0)
   WHERE id=(SELECT id FROM grail_jobs_pending WHERE key_digest=old.key_digest AND admission='blocked'
    ORDER BY priority,id LIMIT 1);
 END;

---- create above / drop below ----

DROP TRIGGER grail_jobs_mark_claimed;
DROP TRIGGER grail_jobs_admit;
DROP TRIGGER grail_jobs_release;
DROP TRIGGER grail_jobs_finish;
CREATE TRIGGER grail_jobs_mark_claimed AFTER UPDATE OF token ON grail_jobs_pending
 WHEN new.token IS NOT NULL AND new.token IS NOT old.token
 BEGIN
  UPDATE grail_jobs_pending SET started_at=CAST(unixepoch('subsec')*1000 AS INTEGER),
   claimed_at=coalesce(claimed_at,CAST(unixepoch('subsec')*1000 AS INTEGER)),
   discard_conflict=CASE WHEN old.claimed_at IS NOT NULL THEN discard_conflict
    WHEN key_digest IS NOT NULL THEN 0 END WHERE id=new.id;
 END;

CREATE TRIGGER grail_jobs_admit AFTER UPDATE OF admission ON grail_jobs_pending
 WHEN new.admission='admit'
 BEGIN
  -- On an increase, the new arrival and older blocked jobs compete for
  -- every available reservation in priority order. Keep the arrival's
  -- scheduled time and stamp previously blocked jobs at promotion.
  UPDATE grail_jobs_pending SET admission='ready',
   available_at=CASE WHEN id=new.id THEN available_at ELSE CAST(unixepoch('subsec')*1000 AS INTEGER) END,
   reserved_until=CAST(unixepoch('subsec')*1000 AS INTEGER)+duration_ms,
   readmitted=coalesce((SELECT generation FROM grail_jobs_clears),0)
   WHERE id IN (SELECT id FROM (
    SELECT id,priority FROM grail_jobs_pending WHERE key_digest=new.key_digest AND admission='blocked'
    UNION ALL SELECT new.id,new.priority
    ORDER BY priority,id LIMIT max(0,new.capacity-(SELECT count(*) FROM grail_jobs_pending
     WHERE key_digest=new.key_digest AND reserved_until IS NOT NULL))));
  UPDATE grail_jobs_pending SET admission='blocked' WHERE id=new.id AND admission='admit';
  UPDATE grail_jobs_pending SET admission='blocked',token=NULL,reserved_until=NULL
   WHERE id=(SELECT id FROM grail_jobs_pending WHERE key_digest=new.key_digest AND reserved_until IS NOT NULL
    AND CASE WHEN token IS NULL THEN reserved_until ELSE available_at END<=CAST(unixepoch('subsec')*1000 AS INTEGER)
    ORDER BY reserved_until LIMIT 1)
   AND EXISTS(SELECT 1 FROM grail_jobs_pending WHERE id=new.id AND admission='blocked');
  DELETE FROM grail_jobs_pending WHERE id=new.id AND admission='blocked' AND discard_conflict=1;
 END;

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

CREATE TRIGGER grail_jobs_finish AFTER DELETE ON grail_jobs_pending
 WHEN old.reserved_until IS NOT NULL
  AND (SELECT count(*) FROM grail_jobs_pending WHERE key_digest=old.key_digest
       AND reserved_until IS NOT NULL)<old.capacity
 BEGIN
  UPDATE grail_jobs_pending SET admission='ready',available_at=CAST(unixepoch('subsec')*1000 AS INTEGER),
   reserved_until=CAST(unixepoch('subsec')*1000 AS INTEGER)+duration_ms,
   readmitted=coalesce((SELECT generation FROM grail_jobs_clears),0)
   WHERE id=(SELECT id FROM grail_jobs_pending WHERE key_digest=old.key_digest AND admission='blocked'
    ORDER BY priority,id LIMIT 1);
 END;

DROP INDEX grail_jobs_lost_turns;
ALTER TABLE grail_jobs_pending DROP COLUMN lost_turn;
