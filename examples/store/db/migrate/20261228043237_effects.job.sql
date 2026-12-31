-- From job (21)
-- One row for each call made with job.Once. It is written before the call, so a row
-- without finished_at is a call whose outcome nobody knows. Rows are never pruned:
-- without its row, a late retry would make the call again.
CREATE TABLE grail_jobs.effects (
    key text PRIMARY KEY,
    attempt text NOT NULL,
    queue text NOT NULL,
    job_id bigint,
    started_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    finished_at timestamp with time zone
);
CREATE INDEX effects_open ON grail_jobs.effects(started_at,key) WHERE finished_at IS NULL;

---- create above / drop below ----

-- Without its row, a late retry would make a call again. The lock keeps new rows out
-- until the table is gone.
LOCK TABLE grail_jobs.effects IN ACCESS EXCLUSIVE MODE;
DO $$
BEGIN
    IF EXISTS (SELECT FROM grail_jobs.effects) THEN
        RAISE EXCEPTION 'Archive the calls in grail_jobs.effects before removing it';
    END IF;
END
$$;

DROP TABLE grail_jobs.effects;
