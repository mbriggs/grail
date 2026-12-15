-- From job (4)
ALTER TABLE grail_jobs_pending ADD COLUMN priority INTEGER NOT NULL DEFAULT 0
 CHECK(priority BETWEEN -2147483648 AND 2147483647);
CREATE INDEX grail_jobs_priority ON grail_jobs_pending(queue,priority,id,available_at)
 WHERE failed_at IS NULL;
DROP INDEX grail_jobs_ready;
CREATE INDEX grail_jobs_ready ON grail_jobs_pending(queue,available_at,priority,id)
 WHERE failed_at IS NULL;

---- create above / drop below ----

CREATE TEMP TABLE grail_jobs_priority_guard (empty INTEGER CHECK (empty = 1));
INSERT INTO grail_jobs_priority_guard SELECT NOT EXISTS (SELECT 1 FROM grail_jobs_pending WHERE priority<>0);
DROP TABLE grail_jobs_priority_guard;
DROP INDEX grail_jobs_priority;
DROP INDEX grail_jobs_ready;
CREATE INDEX grail_jobs_ready ON grail_jobs_pending(queue, available_at, id) WHERE failed_at IS NULL;
ALTER TABLE grail_jobs_pending DROP COLUMN priority;
