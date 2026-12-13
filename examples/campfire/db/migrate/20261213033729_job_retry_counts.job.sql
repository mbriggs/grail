-- From job (4)
-- Keys are stable application rule names. The default policy continues to
-- use attempts, so in-flight jobs retain their existing retry budgets.
ALTER TABLE grail_jobs.pending ADD COLUMN retry_counts jsonb NOT NULL DEFAULT '{}'
    CHECK (jsonb_typeof(retry_counts) = 'object');

-- Both the legacy job-ID API and failure-ID administration reset attempts.
-- Cover older operator binaries as well as newly deployed ones.
CREATE FUNCTION grail_jobs.reset_retry_counts() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.retry_counts := '{}';
    RETURN NEW;
END
$$;
CREATE TRIGGER reset_retry_counts BEFORE UPDATE OF attempts ON grail_jobs.pending
    FOR EACH ROW WHEN (NEW.attempts = 0) EXECUTE FUNCTION grail_jobs.reset_retry_counts();

---- create above / drop below ----

DO $$
BEGIN
    LOCK TABLE grail_jobs.pending IN ACCESS EXCLUSIVE MODE;
    IF EXISTS (SELECT FROM grail_jobs.pending WHERE retry_counts <> '{}') THEN
        RAISE EXCEPTION 'Resolve jobs with named retry counts before rolling back';
    END IF;
END $$;
DROP TRIGGER reset_retry_counts ON grail_jobs.pending;
DROP FUNCTION grail_jobs.reset_retry_counts();
ALTER TABLE grail_jobs.pending DROP COLUMN retry_counts;
