-- From job (16)
DROP TRIGGER grail_jobs_admit;
DROP TRIGGER grail_jobs_release;
DROP TRIGGER grail_jobs_finish;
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
  UPDATE grail_jobs_pending SET admission='ready',available_at=CAST(unixepoch('subsec')*1000 AS INTEGER),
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

---- create above / drop below ----

DROP TRIGGER grail_jobs_admit;
DROP TRIGGER grail_jobs_release;
DROP TRIGGER grail_jobs_finish;
CREATE TRIGGER grail_jobs_admit AFTER UPDATE OF admission ON grail_jobs_pending
 WHEN new.admission='admit'
 BEGIN
  UPDATE grail_jobs_pending SET admission='ready',reserved_until=CAST(unixepoch('subsec')*1000 AS INTEGER)+duration_ms,
   readmitted=coalesce((SELECT generation FROM grail_jobs_clears),0)
   WHERE id=new.id AND (SELECT count(*) FROM grail_jobs_pending
    WHERE key_digest=new.key_digest AND reserved_until IS NOT NULL)<new.capacity;
  UPDATE grail_jobs_pending SET admission='blocked' WHERE id=new.id AND admission='admit';
  UPDATE grail_jobs_pending SET admission='blocked',token=NULL,reserved_until=NULL
   WHERE id=(SELECT id FROM grail_jobs_pending WHERE key_digest=new.key_digest AND reserved_until IS NOT NULL
    AND CASE WHEN token IS NULL THEN reserved_until ELSE available_at END<=CAST(unixepoch('subsec')*1000 AS INTEGER)
    ORDER BY reserved_until LIMIT 1)
   AND EXISTS(SELECT 1 FROM grail_jobs_pending WHERE id=new.id AND admission='blocked');
  DELETE FROM grail_jobs_pending WHERE id=new.id AND admission='blocked' AND discard_conflict=1;
 END;

CREATE TRIGGER grail_jobs_release AFTER UPDATE OF reserved_until ON grail_jobs_pending
 WHEN old.reserved_until IS NOT NULL AND new.reserved_until IS NULL
 BEGIN
  UPDATE grail_jobs_pending SET admission='ready',available_at=CAST(unixepoch('subsec')*1000 AS INTEGER),
   reserved_until=CAST(unixepoch('subsec')*1000 AS INTEGER)+duration_ms,
   readmitted=coalesce((SELECT generation FROM grail_jobs_clears),0)
   WHERE id=(SELECT id FROM grail_jobs_pending WHERE key_digest=old.key_digest AND admission='blocked'
    AND id<>old.id ORDER BY priority,id LIMIT 1);
 END;

CREATE TRIGGER grail_jobs_finish AFTER DELETE ON grail_jobs_pending
 WHEN old.reserved_until IS NOT NULL
 BEGIN
  UPDATE grail_jobs_pending SET admission='ready',available_at=CAST(unixepoch('subsec')*1000 AS INTEGER),
   reserved_until=CAST(unixepoch('subsec')*1000 AS INTEGER)+duration_ms,
   readmitted=coalesce((SELECT generation FROM grail_jobs_clears),0)
   WHERE id=(SELECT id FROM grail_jobs_pending WHERE key_digest=old.key_digest AND admission='blocked'
    ORDER BY priority,id LIMIT 1);
 END;
