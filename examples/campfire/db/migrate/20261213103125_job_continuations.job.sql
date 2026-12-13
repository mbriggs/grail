-- From job (18)
-- A continuation stays on the original job, including while it is parked.
ALTER TABLE grail_jobs.pending ADD COLUMN continuation jsonb NOT NULL DEFAULT '{}'
    CHECK (jsonb_typeof(continuation) = 'object');

---- create above / drop below ----

LOCK TABLE grail_jobs.pending IN ACCESS EXCLUSIVE MODE;
DO $$
BEGIN
    IF EXISTS (SELECT FROM grail_jobs.pending WHERE continuation <> '{}') THEN
        RAISE EXCEPTION 'Drain or discard resumable jobs before rolling back';
    END IF;
END
$$;
ALTER TABLE grail_jobs.pending DROP COLUMN continuation;
