-- From job (8)
ALTER TABLE grail_jobs.deliveries
    ADD COLUMN headers jsonb CHECK (jsonb_typeof(headers)='array');

---- create above / drop below ----

LOCK TABLE grail_jobs.deliveries IN ACCESS EXCLUSIVE MODE;
DO $$
BEGIN
    IF EXISTS (SELECT FROM grail_jobs.deliveries WHERE headers IS NOT NULL) THEN
        RAISE EXCEPTION 'Drain and archive job data containing custom headers before rollback';
    END IF;
END $$;
ALTER TABLE grail_jobs.deliveries DROP COLUMN headers;
