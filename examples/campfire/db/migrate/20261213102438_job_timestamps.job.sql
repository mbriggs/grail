-- From job (17)
-- Existing available_at values may be lease deadlines, promotion times or
-- infinity. Leave historical timestamps unknown until the next submission.
ALTER TABLE grail_jobs.pending
    ADD COLUMN enqueued_at timestamptz,
    ADD COLUMN scheduled_at timestamptz,
    ALTER COLUMN available_at SET DEFAULT statement_timestamp();

CREATE FUNCTION grail_jobs.stamp_submission() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.enqueued_at := statement_timestamp();
    NEW.scheduled_at := NEW.available_at;
    RETURN NEW;
END
$$;

CREATE TRIGGER stamp_enqueue BEFORE INSERT ON grail_jobs.pending
    FOR EACH ROW EXECUTE FUNCTION grail_jobs.stamp_submission();

-- Automatic retry clears the claim and writes failed_at even when NULL.
-- Manual replay, lease expiry, slot transfer and parking are not submissions.
CREATE TRIGGER stamp_reschedule BEFORE UPDATE OF failed_at ON grail_jobs.pending
    FOR EACH ROW WHEN (OLD.claim_token IS NOT NULL AND NEW.claim_token IS NULL
        AND NEW.failed_at IS NULL) EXECUTE FUNCTION grail_jobs.stamp_submission();

---- create above / drop below ----

DROP TRIGGER stamp_reschedule ON grail_jobs.pending;
DROP TRIGGER stamp_enqueue ON grail_jobs.pending;
DROP FUNCTION grail_jobs.stamp_submission();
ALTER TABLE grail_jobs.pending
    ALTER COLUMN available_at SET DEFAULT now(),
    DROP COLUMN scheduled_at,
    DROP COLUMN enqueued_at;
