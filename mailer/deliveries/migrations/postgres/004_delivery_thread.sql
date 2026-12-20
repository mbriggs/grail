ALTER TABLE grail_jobs.deliveries
    ADD COLUMN in_reply_to text,
    ADD COLUMN reference_ids text[];

---- create above / drop below ----

LOCK TABLE grail_jobs.deliveries IN ACCESS EXCLUSIVE MODE;
DO $$
BEGIN
    IF EXISTS (SELECT FROM grail_jobs.deliveries WHERE
        in_reply_to IS NOT NULL OR reference_ids IS NOT NULL) THEN
        RAISE EXCEPTION 'Drain and archive job data containing threaded deliveries before rollback';
    END IF;
END $$;
ALTER TABLE grail_jobs.deliveries
    DROP COLUMN in_reply_to,
    DROP COLUMN reference_ids;
