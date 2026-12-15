-- From job (2)
ALTER TABLE grail_jobs.deliveries
    ADD COLUMN recipient_name text,
    ADD COLUMN from_name text,
    ADD COLUMN reply_to text,
    ADD COLUMN reply_to_name text,
    ADD COLUMN sender text,
    ADD COLUMN message_id text,
    ADD COLUMN html text,
    ADD COLUMN attachments jsonb;

---- create above / drop below ----

LOCK TABLE grail_jobs.deliveries IN ACCESS EXCLUSIVE MODE;
DO $$
BEGIN
    IF EXISTS (SELECT FROM grail_jobs.deliveries WHERE
        coalesce(recipient_name, from_name, reply_to, reply_to_name,
                 sender, message_id, html) IS NOT NULL OR attachments IS NOT NULL) THEN
        RAISE EXCEPTION 'Drain and archive job data containing rich deliveries before rollback';
    END IF;
END $$;
ALTER TABLE grail_jobs.deliveries
    DROP COLUMN recipient_name,
    DROP COLUMN from_name,
    DROP COLUMN reply_to,
    DROP COLUMN reply_to_name,
    DROP COLUMN sender,
    DROP COLUMN message_id,
    DROP COLUMN html,
    DROP COLUMN attachments;
