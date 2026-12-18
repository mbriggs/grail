-- From job (5)
ALTER TABLE grail_jobs_pending ADD COLUMN key_digest BLOB;
ALTER TABLE grail_jobs_pending ADD COLUMN capacity INTEGER;
ALTER TABLE grail_jobs_pending ADD COLUMN duration_ms INTEGER;
ALTER TABLE grail_jobs_pending ADD COLUMN discard_conflict INTEGER;
ALTER TABLE grail_jobs_pending ADD COLUMN reserved_until INTEGER;
ALTER TABLE grail_jobs_pending ADD COLUMN admission TEXT NOT NULL DEFAULT 'ready'
 CHECK (admission IN ('ready','scheduled','blocked','admit'));

CREATE INDEX grail_jobs_keys ON grail_jobs_pending(key_digest,capacity) WHERE key_digest IS NOT NULL;
CREATE INDEX grail_jobs_holders ON grail_jobs_pending(key_digest,reserved_until)
 WHERE reserved_until IS NOT NULL;
CREATE INDEX grail_jobs_waiters ON grail_jobs_pending(key_digest,priority,id) WHERE admission='blocked';
CREATE INDEX grail_jobs_schedules ON grail_jobs_pending(available_at,priority,id) WHERE admission='scheduled';
CREATE INDEX grail_jobs_expiry ON grail_jobs_pending(CASE WHEN token IS NULL THEN reserved_until ELSE available_at END)
 WHERE reserved_until IS NOT NULL;
DROP INDEX grail_jobs_priority;
DROP INDEX grail_jobs_ready;
CREATE INDEX grail_jobs_priority ON grail_jobs_pending(queue,priority,id,available_at)
 WHERE failed_at IS NULL AND admission='ready';
CREATE INDEX grail_jobs_ready ON grail_jobs_pending(queue,available_at,priority,id)
 WHERE failed_at IS NULL AND admission='ready';

-- SQLite serializes writers. Counting indexed holders requires no separate
-- semaphore row or cleanup when the last job for a key disappears.
CREATE TRIGGER grail_jobs_register AFTER INSERT ON grail_jobs_pending
 WHEN new.key_digest IS NOT NULL
 BEGIN
  SELECT RAISE(ABORT,'inconsistent concurrency limit')
   WHERE (SELECT capacity FROM grail_jobs_pending WHERE key_digest=new.key_digest AND id<>new.id LIMIT 1)<>new.capacity;
  UPDATE grail_jobs_pending SET admission=CASE WHEN new.available_at<=CAST(unixepoch('subsec')*1000 AS INTEGER)
   THEN 'admit' ELSE 'scheduled' END WHERE id=new.id;
 END;

-- The transient admit state is entered by insert, dispatch and manual retry.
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

-- Expired holders rejoin the line behind the waiter taking their place.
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

---- create above / drop below ----

CREATE TEMP TABLE grail_jobs_limit_guard (empty INTEGER CHECK (empty = 1));
INSERT INTO grail_jobs_limit_guard SELECT NOT EXISTS (SELECT 1 FROM grail_jobs_pending WHERE key_digest IS NOT NULL);
DROP TABLE grail_jobs_limit_guard;
DROP TRIGGER grail_jobs_finish;
DROP TRIGGER grail_jobs_release;
DROP TRIGGER grail_jobs_admit;
DROP TRIGGER grail_jobs_register;
DROP INDEX grail_jobs_expiry;
DROP INDEX grail_jobs_schedules;
DROP INDEX grail_jobs_waiters;
DROP INDEX grail_jobs_holders;
DROP INDEX grail_jobs_keys;
DROP INDEX grail_jobs_ready;
DROP INDEX grail_jobs_priority;
CREATE INDEX grail_jobs_priority ON grail_jobs_pending(queue,priority,id,available_at) WHERE failed_at IS NULL;
CREATE INDEX grail_jobs_ready ON grail_jobs_pending(queue,available_at,priority,id) WHERE failed_at IS NULL;
ALTER TABLE grail_jobs_pending DROP COLUMN admission;
ALTER TABLE grail_jobs_pending DROP COLUMN reserved_until;
ALTER TABLE grail_jobs_pending DROP COLUMN discard_conflict;
ALTER TABLE grail_jobs_pending DROP COLUMN duration_ms;
ALTER TABLE grail_jobs_pending DROP COLUMN capacity;
ALTER TABLE grail_jobs_pending DROP COLUMN key_digest;
