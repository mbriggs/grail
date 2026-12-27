-- From job (20)
-- A task that has never succeeded is late from here on. Tasks from before this count
-- from the migration, because that is when successes began to be kept.
ALTER TABLE grail_jobs.recurring_tasks ADD COLUMN registered_at timestamp with time zone DEFAULT statement_timestamp() NOT NULL;

---- create above / drop below ----

ALTER TABLE grail_jobs.recurring_tasks DROP COLUMN registered_at;
