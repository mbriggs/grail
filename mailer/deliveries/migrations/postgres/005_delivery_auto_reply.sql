ALTER TABLE grail_jobs.deliveries
    ADD COLUMN auto_reply boolean NOT NULL DEFAULT false;

---- create above / drop below ----

LOCK TABLE grail_jobs.deliveries IN ACCESS EXCLUSIVE MODE;
DO $$
BEGIN
    IF EXISTS (SELECT FROM grail_jobs.deliveries WHERE auto_reply) THEN
        RAISE EXCEPTION 'Drain and archive job data containing automatic replies before rollback';
    END IF;
END $$;
ALTER TABLE grail_jobs.deliveries DROP COLUMN auto_reply;
