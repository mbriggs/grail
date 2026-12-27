-- From job (19)
-- A job remembers the recurring task that queued it. Jobs queued before this don't.
-- A task that is removed and comes back has another ID, so it starts over.
ALTER TABLE grail_jobs_pending ADD COLUMN task_id INTEGER;
CREATE INDEX grail_jobs_task ON grail_jobs_pending(task_id) WHERE task_id IS NOT NULL;
CREATE TABLE grail_jobs_task_successes (
 task_id INTEGER PRIMARY KEY,
 succeeded_at INTEGER NOT NULL
) STRICT;
CREATE TRIGGER grail_jobs_forget_successes AFTER DELETE ON grail_jobs_recurring_tasks
 BEGIN
  DELETE FROM grail_jobs_task_successes WHERE task_id=old.id;
 END;

---- create above / drop below ----

DROP TRIGGER grail_jobs_forget_successes;
DROP TABLE grail_jobs_task_successes;
DROP INDEX grail_jobs_task;
ALTER TABLE grail_jobs_pending DROP COLUMN task_id;
