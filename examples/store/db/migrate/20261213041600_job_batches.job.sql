CREATE TABLE grail_jobs.batches (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    description text NOT NULL,
    metadata jsonb NOT NULL,
    on_success jsonb,
    on_failure jsonb,
    on_finish jsonb,
    total bigint NOT NULL DEFAULT 0,
    pending bigint NOT NULL DEFAULT 0,
    failed bigint NOT NULL DEFAULT 0,
    started_at timestamptz,
    finished_at timestamptz,
    callback_error text,
    callback_attempt timestamptz,
    CHECK (pending >= 0 AND failed >= 0 AND pending + failed <= total),
    CHECK (finished_at IS NULL OR (started_at IS NOT NULL AND pending=0))
);
CREATE INDEX batches_stalled ON grail_jobs.batches(callback_attempt,id) WHERE finished_at IS NULL AND pending=0;
CREATE INDEX batches_clearable ON grail_jobs.batches(finished_at) WHERE failed=0 AND finished_at IS NOT NULL;
ALTER TABLE grail_jobs.pending ADD COLUMN batch_id bigint REFERENCES grail_jobs.batches;
CREATE INDEX pending_batch ON grail_jobs.pending(batch_id) WHERE batch_id IS NOT NULL;

-- A callback is an ordinary independent job carrying an immutable snapshot.
-- The caller already owns the batch row. Keep the pair of callback inserts
-- atomic even when one of them fails and needs to be retried by maintenance.
CREATE FUNCTION grail_jobs.finish_batch(bid bigint) RETURNS boolean LANGUAGE plpgsql AS $$
DECLARE
    b grail_jobs.batches;
    cb jsonb;
    result jsonb;
BEGIN
    UPDATE grail_jobs.batches SET finished_at=clock_timestamp(),callback_error=NULL
    WHERE id=bid AND pending=0 AND started_at IS NOT NULL AND finished_at IS NULL
    RETURNING * INTO b;
    IF NOT FOUND THEN RETURN false; END IF;
    result := jsonb_build_object('ID',b.id,'Description',b.description,'Metadata',b.metadata,
        'Total',b.total,'Completed',b.total-b.failed,'Failed',b.failed,'FinishedAt',b.finished_at);
    FOREACH cb IN ARRAY ARRAY[CASE WHEN b.failed>0 THEN b.on_failure ELSE b.on_success END,b.on_finish]
    LOOP
        IF cb IS NOT NULL THEN
            INSERT INTO grail_jobs.pending(queue,payload,priority,available_at)
            VALUES(cb->>'Queue',result,(cb->>'Priority')::integer,
                   coalesce((cb->>'At')::timestamptz,clock_timestamp()));
        END IF;
    END LOOP;
    RETURN true;
EXCEPTION
    WHEN serialization_failure OR deadlock_detected THEN RAISE;
    WHEN OTHERS THEN
        UPDATE grail_jobs.batches SET callback_error=SQLSTATE,callback_attempt=clock_timestamp() WHERE id=bid;
        RETURN false;
END
$$;

-- Account for each COPY once per batch, before admission can discard rows.
-- The update serializes additions with the last terminal transition.
CREATE FUNCTION grail_jobs.add_batch_jobs() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE g record; k bytea;
BEGIN
    -- Dispatch and release take key locks before they can resolve a batch.
    -- Follow that order here too, including mixed COPY input.
    IF NOT EXISTS (SELECT FROM inserted WHERE batch_id IS NOT NULL) THEN RETURN NULL; END IF;
    FOR k IN SELECT DISTINCT concurrency_key FROM inserted WHERE concurrency_key IS NOT NULL ORDER BY concurrency_key LOOP
        PERFORM pg_advisory_xact_lock(hashtextextended(encode(k,'hex'),1729));
    END LOOP;
    FOR g IN SELECT batch_id,count(*) AS n FROM inserted WHERE batch_id IS NOT NULL
             GROUP BY batch_id ORDER BY batch_id
    LOOP
        UPDATE grail_jobs.batches SET total=total+g.n,pending=pending+g.n
        WHERE id=g.batch_id AND finished_at IS NULL;
        IF NOT FOUND THEN RAISE EXCEPTION 'batch % already finished',g.batch_id USING ERRCODE='GB001'; END IF;
    END LOOP;
    RETURN NULL;
END
$$;
CREATE FUNCTION grail_jobs.reject_batch_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'cannot change batch membership';
END
$$;
CREATE TRIGGER account_batch BEFORE UPDATE OF batch_id ON grail_jobs.pending
    FOR EACH ROW WHEN (OLD.batch_id IS DISTINCT FROM NEW.batch_id)
    EXECUTE FUNCTION grail_jobs.reject_batch_change();
CREATE TRIGGER account_batch_insert AFTER INSERT ON grail_jobs.pending
    REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.add_batch_jobs();

CREATE FUNCTION grail_jobs.resolve_batch(bid bigint,n bigint,failures bigint) RETURNS void LANGUAGE plpgsql AS $$
DECLARE ready boolean;
BEGIN
    UPDATE grail_jobs.batches SET pending=pending-n,failed=failed+failures
    WHERE id=bid RETURNING pending=0 AND started_at IS NOT NULL INTO ready;
    IF ready THEN PERFORM grail_jobs.finish_batch(bid); END IF;
END
$$;

-- Terminal failures have already resolved. A later operator retry runs
-- independently and cannot revise a batch's immutable outcome.
CREATE FUNCTION grail_jobs.batch_failure() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.failed_at IS NULL AND NEW.failed_at IS NOT NULL THEN
        IF OLD.concurrency_key IS NOT NULL THEN
            PERFORM pg_advisory_xact_lock(hashtextextended(encode(OLD.concurrency_key,'hex'),1729));
        END IF;
        PERFORM grail_jobs.resolve_batch(OLD.batch_id,1,1);
    ELSIF OLD.failed_at IS NOT NULL AND NEW.failed_at IS NULL THEN
        NEW.batch_id := NULL;
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER batch_failure BEFORE UPDATE OF failed_at ON grail_jobs.pending
    FOR EACH ROW WHEN (OLD.batch_id IS NOT NULL) EXECUTE FUNCTION grail_jobs.batch_failure();

CREATE FUNCTION grail_jobs.remove_batch_jobs() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE g record;
BEGIN
    FOR g IN SELECT batch_id,count(*) AS n FROM deleted WHERE batch_id IS NOT NULL AND failed_at IS NULL
             GROUP BY batch_id ORDER BY batch_id
    LOOP
        PERFORM grail_jobs.resolve_batch(g.batch_id,g.n,0);
    END LOOP;
    RETURN NULL;
END
$$;
CREATE TRIGGER remove_batch_jobs AFTER DELETE ON grail_jobs.pending
    REFERENCING OLD TABLE AS deleted FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.remove_batch_jobs();

---- create above / drop below ----

DO $$
BEGIN
    LOCK TABLE grail_jobs.pending,grail_jobs.batches IN ACCESS EXCLUSIVE MODE;
    IF EXISTS (SELECT FROM grail_jobs.batches WHERE finished_at IS NULL OR failed>0) THEN
        RAISE EXCEPTION 'resolve unfinished batches and archive failed batches before rollback';
    END IF;
END
$$;
DROP TRIGGER remove_batch_jobs ON grail_jobs.pending;
DROP TRIGGER batch_failure ON grail_jobs.pending;
DROP TRIGGER account_batch_insert ON grail_jobs.pending;
DROP TRIGGER account_batch ON grail_jobs.pending;
DROP FUNCTION grail_jobs.remove_batch_jobs();
DROP FUNCTION grail_jobs.batch_failure();
DROP FUNCTION grail_jobs.resolve_batch(bigint,bigint,bigint);
DROP FUNCTION grail_jobs.add_batch_jobs();
DROP FUNCTION grail_jobs.reject_batch_change();
DROP FUNCTION grail_jobs.finish_batch(bigint);
ALTER TABLE grail_jobs.pending DROP COLUMN batch_id;
DROP TABLE grail_jobs.batches;
