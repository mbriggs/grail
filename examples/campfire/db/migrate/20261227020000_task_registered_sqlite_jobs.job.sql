-- From job (20)
-- A task that has never succeeded is late from here on. Tasks from before this count
-- from the migration, because that is when successes began to be kept.
ALTER TABLE grail_jobs_recurring_tasks ADD COLUMN registered_at INTEGER;
UPDATE grail_jobs_recurring_tasks SET registered_at=CAST(unixepoch('subsec') * 1000 AS INTEGER);
CREATE TRIGGER grail_jobs_register_task AFTER INSERT ON grail_jobs_recurring_tasks
 BEGIN
  UPDATE grail_jobs_recurring_tasks SET registered_at=CAST(unixepoch('subsec') * 1000 AS INTEGER) WHERE id=new.id;
 END;

---- create above / drop below ----

DROP TRIGGER grail_jobs_register_task;
ALTER TABLE grail_jobs_recurring_tasks DROP COLUMN registered_at;
