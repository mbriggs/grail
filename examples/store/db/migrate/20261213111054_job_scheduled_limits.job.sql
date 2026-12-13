-- From job (20)
-- A scheduled job needs a consistent limit, but no slot until it is due.
-- Serialize limit checks with row locks so bulk scheduling does not retain
-- a PostgreSQL advisory lock per future key for the entire transaction.
LOCK TABLE grail_jobs.pending IN ACCESS EXCLUSIVE MODE;
CREATE TABLE grail_jobs.key_limits (
    digest bytea PRIMARY KEY,
    capacity integer NOT NULL
);
INSERT INTO grail_jobs.key_limits
    SELECT DISTINCT concurrency_key,concurrency_limit FROM grail_jobs.pending
    WHERE concurrency_key IS NOT NULL;

-- Acquire immediate admission locks before limit rows and batch counters.
-- A separate statement after ON CONFLICT sees the winning transaction's
-- capacity. WHERE false locks the row without rewriting it on every enqueue.
CREATE FUNCTION grail_jobs.check_inserted_limits() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE k bytea;
BEGIN
    IF NOT EXISTS (SELECT FROM inserted WHERE concurrency_key IS NOT NULL) THEN RETURN NULL; END IF;
    FOR k IN SELECT DISTINCT concurrency_key FROM inserted
        WHERE concurrency_key IS NOT NULL AND admission_id IS NOT NULL ORDER BY concurrency_key
    LOOP
        PERFORM pg_advisory_xact_lock(hashtextextended(encode(k,'hex'),1729));
    END LOOP;
    INSERT INTO grail_jobs.key_limits(digest,capacity)
        SELECT concurrency_key,min(concurrency_limit) FROM inserted
        WHERE concurrency_key IS NOT NULL GROUP BY concurrency_key ORDER BY concurrency_key
        ON CONFLICT(digest) DO UPDATE SET capacity=excluded.capacity WHERE false;
    IF EXISTS (SELECT FROM inserted i JOIN grail_jobs.key_limits l ON l.digest=i.concurrency_key
               WHERE i.concurrency_limit<>l.capacity) THEN
        RAISE EXCEPTION 'Inconsistent concurrency limits for a shared job key';
    END IF;
    RETURN NULL;
END
$$;
CREATE TRIGGER account_admission_limits AFTER INSERT ON grail_jobs.pending
    REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.check_inserted_limits();

-- Run after release_deleted (admission lock) and before remove_batch_jobs.
CREATE FUNCTION grail_jobs.release_limits() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (SELECT FROM deleted WHERE concurrency_key IS NOT NULL) THEN RETURN NULL; END IF;
    PERFORM FROM grail_jobs.key_limits WHERE digest IN (SELECT concurrency_key FROM deleted)
        ORDER BY digest FOR UPDATE;
    DELETE FROM grail_jobs.key_limits l WHERE digest IN (SELECT concurrency_key FROM deleted)
        AND NOT EXISTS (SELECT FROM grail_jobs.pending WHERE concurrency_key=l.digest);
    RETURN NULL;
END
$$;
CREATE TRIGGER release_limits AFTER DELETE ON grail_jobs.pending
    REFERENCING OLD TABLE AS deleted FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.release_limits();

CREATE FUNCTION grail_jobs.admit_ready() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE k bytea;
BEGIN
    FOR k IN SELECT DISTINCT concurrency_key FROM inserted
        WHERE concurrency_key IS NOT NULL AND admission_id IS NOT NULL ORDER BY concurrency_key
    LOOP
        PERFORM grail_jobs.dispatch(k);
    END LOOP;
    RETURN NULL;
END
$$;
DROP TRIGGER admit_inserted ON grail_jobs.pending;
CREATE TRIGGER admit_inserted AFTER INSERT ON grail_jobs.pending
    REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.admit_ready();

-- Batch accounting follows the same lock order. The first trigger has
-- already acquired all required admission locks.
CREATE FUNCTION grail_jobs.count_inserted() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE g record;
BEGIN
    IF NOT EXISTS (SELECT FROM inserted WHERE batch_id IS NOT NULL) THEN RETURN NULL; END IF;
    PERFORM FROM grail_jobs.batch_counts c WHERE c.batch_id IN (SELECT batch_id FROM inserted)
        ORDER BY c.batch_id,c.bucket FOR UPDATE;
    INSERT INTO grail_jobs.batch_counts AS c(batch_id,bucket,remaining)
    SELECT batch_id,id%16,count(*) FROM inserted WHERE batch_id IS NOT NULL
        GROUP BY batch_id,id%16 ORDER BY batch_id,id%16
    ON CONFLICT(batch_id,bucket) DO UPDATE SET remaining=c.remaining+excluded.remaining;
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

DROP TRIGGER account_batch_insert ON grail_jobs.pending;
CREATE TRIGGER account_batch_insert AFTER INSERT ON grail_jobs.pending
    REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.count_inserted();

---- create above / drop below ----

LOCK TABLE grail_jobs.pending IN ACCESS EXCLUSIVE MODE;
DROP TRIGGER account_admission_limits ON grail_jobs.pending;
DROP TRIGGER release_limits ON grail_jobs.pending;
DROP TRIGGER account_batch_insert ON grail_jobs.pending;
DROP TRIGGER admit_inserted ON grail_jobs.pending;
CREATE TRIGGER account_batch_insert AFTER INSERT ON grail_jobs.pending
    REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.count_batch_insert();
CREATE TRIGGER admit_inserted AFTER INSERT ON grail_jobs.pending
    REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.admit_inserted();
DROP FUNCTION grail_jobs.check_inserted_limits(),grail_jobs.release_limits(),
    grail_jobs.admit_ready(),grail_jobs.count_inserted();
DROP TABLE grail_jobs.key_limits;
