-- From job (18)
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


---- create above / drop below ----

DROP TRIGGER grail_jobs_register;
CREATE TRIGGER grail_jobs_register AFTER INSERT ON grail_jobs_pending
 WHEN new.key_digest IS NOT NULL
 BEGIN
  UPDATE grail_jobs_pending SET capacity=new.capacity WHERE key_digest=new.key_digest AND id<>new.id;
  UPDATE grail_jobs_pending SET admission=CASE WHEN new.available_at<=CAST(unixepoch('subsec')*1000 AS INTEGER)
   THEN 'admit' ELSE 'scheduled' END WHERE id=new.id;
 END;
