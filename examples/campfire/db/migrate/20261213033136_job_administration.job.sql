-- From job (3)
CREATE TABLE grail_jobs.pauses (
    queue text PRIMARY KEY,
    created_at timestamptz NOT NULL DEFAULT statement_timestamp()
);

ALTER TABLE grail_jobs.pending
    ADD COLUMN priority integer NOT NULL DEFAULT 0,
    ADD COLUMN failure_id bigint;
CREATE INDEX pending_priority ON grail_jobs.pending(queue, priority, id) WHERE failed_at IS NULL;

-- Give each terminal transition its own identity, including failures from
-- workers still running the previous code during a rolling upgrade.
CREATE SEQUENCE grail_jobs.failure_ids OWNED BY grail_jobs.pending.failure_id;
UPDATE grail_jobs.pending SET failure_id = nextval('grail_jobs.failure_ids') WHERE failed_at IS NOT NULL;
ALTER TABLE grail_jobs.pending
    ADD CONSTRAINT failure_identity CHECK ((failed_at IS NULL) = (failure_id IS NULL));
CREATE UNIQUE INDEX pending_failure_id ON grail_jobs.pending(queue, failure_id) WHERE failure_id IS NOT NULL;

CREATE FUNCTION grail_jobs.identify_failure() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.failed_at IS NULL THEN
        NEW.failure_id := NULL;
    ELSIF TG_OP = 'INSERT' OR OLD.failed_at IS NULL THEN
        NEW.failure_id := nextval('grail_jobs.failure_ids');
    ELSE
        NEW.failure_id := OLD.failure_id;
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER identify_failure BEFORE INSERT OR UPDATE OF failed_at ON grail_jobs.pending
    FOR EACH ROW EXECUTE FUNCTION grail_jobs.identify_failure();

---- create above / drop below ----

DO $$
BEGIN
    LOCK TABLE grail_jobs.pauses, grail_jobs.pending IN ACCESS EXCLUSIVE MODE;
    IF EXISTS (SELECT FROM grail_jobs.pauses) OR
       EXISTS (SELECT FROM grail_jobs.pending WHERE priority <> 0 OR failure_id IS NOT NULL) THEN
        RAISE EXCEPTION 'Resume queues and resolve prioritized and failed jobs before rolling back';
    END IF;
END $$;
DROP TRIGGER identify_failure ON grail_jobs.pending;
DROP FUNCTION grail_jobs.identify_failure();
ALTER TABLE grail_jobs.pending DROP COLUMN failure_id, DROP COLUMN priority;
DROP TABLE grail_jobs.pauses;
