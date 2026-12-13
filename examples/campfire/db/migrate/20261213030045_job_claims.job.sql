-- From job (2)
ALTER TABLE grail_jobs.pending
    ADD COLUMN claim_token text,
    ADD COLUMN failed_at timestamptz,
    ADD COLUMN last_error text,
    ADD CONSTRAINT failed_unclaimed CHECK (failed_at IS NULL OR claim_token IS NULL);
CREATE INDEX pending_failed ON grail_jobs.pending(queue, failed_at, id) WHERE failed_at IS NOT NULL;
DROP INDEX grail_jobs.pending_ready;
CREATE INDEX pending_ready ON grail_jobs.pending(queue, available_at, id) WHERE failed_at IS NULL;

---- create above / drop below ----

-- Refuse to lose failures or release live claims into an older worker.
DO $$
BEGIN
    LOCK TABLE grail_jobs.pending IN ACCESS EXCLUSIVE MODE;
    IF EXISTS (SELECT FROM grail_jobs.pending WHERE failed_at IS NOT NULL OR claim_token IS NOT NULL) THEN
        RAISE EXCEPTION 'Resolve failed and claimed jobs before rolling back';
    END IF;
END $$;
DROP INDEX grail_jobs.pending_ready;
CREATE INDEX pending_ready ON grail_jobs.pending(queue, available_at, id);
ALTER TABLE grail_jobs.pending DROP COLUMN claim_token, DROP COLUMN failed_at, DROP COLUMN last_error;
