ALTER TABLE grail_jobs.deliveries
    ADD COLUMN to_addresses jsonb,
    ADD COLUMN cc_addresses jsonb,
    ADD COLUMN bcc_addresses jsonb;

---- create above / drop below ----

LOCK TABLE grail_jobs.deliveries IN ACCESS EXCLUSIVE MODE;
DO $$
BEGIN
    IF EXISTS (SELECT FROM grail_jobs.deliveries WHERE
        coalesce(to_addresses, cc_addresses, bcc_addresses) IS NOT NULL) THEN
        RAISE EXCEPTION 'Drain and archive job data containing recipient lists before rollback';
    END IF;
END $$;
ALTER TABLE grail_jobs.deliveries
    DROP COLUMN to_addresses,
    DROP COLUMN cc_addresses,
    DROP COLUMN bcc_addresses;
