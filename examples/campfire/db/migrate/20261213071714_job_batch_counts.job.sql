-- From job (13)
-- Spread concurrent acknowledgements over at most sixteen rows per active
-- batch. A drained bucket folds its totals into the original batch row.
-- That row remains the single gate for additions and final completion.
LOCK TABLE grail_jobs.pending,grail_jobs.batches IN ACCESS EXCLUSIVE MODE;
CREATE TABLE grail_jobs.batch_counts (
    batch_id bigint NOT NULL REFERENCES grail_jobs.batches,
    bucket smallint NOT NULL,
    remaining bigint NOT NULL CHECK (remaining >= 0),
    resolved bigint NOT NULL DEFAULT 0 CHECK (resolved >= 0),
    failures bigint NOT NULL DEFAULT 0 CHECK (failures BETWEEN 0 AND resolved),
    PRIMARY KEY(batch_id,bucket)
);
INSERT INTO grail_jobs.batch_counts(batch_id,bucket,remaining)
SELECT batch_id,id%16,count(*) FROM grail_jobs.pending
WHERE batch_id IS NOT NULL AND failed_at IS NULL GROUP BY batch_id,id%16;

CREATE VIEW grail_jobs.batch_status AS
SELECT b.id,b.description,b.metadata,b.total,b.pending-c.resolved AS pending,
       b.failed+c.failures AS failed,b.started_at,b.finished_at,b.callback_error
FROM grail_jobs.batches b CROSS JOIN LATERAL (
    SELECT coalesce(sum(resolved),0)::bigint AS resolved,coalesce(sum(failures),0)::bigint AS failures
    FROM grail_jobs.batch_counts WHERE batch_id=b.id
) c;

-- Lock concurrency keys, then counters, then batch rows. An addition takes
-- every existing counter for its batches before updating the parent. This
-- also covers further COPYs into the same batch in the transaction.
CREATE FUNCTION grail_jobs.count_batch_insert() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE k bytea; g record;
BEGIN
    IF NOT EXISTS (SELECT FROM inserted WHERE batch_id IS NOT NULL) THEN RETURN NULL; END IF;
    FOR k IN SELECT DISTINCT concurrency_key FROM inserted WHERE concurrency_key IS NOT NULL ORDER BY concurrency_key LOOP
        PERFORM pg_advisory_xact_lock(hashtextextended(encode(k,'hex'),1729));
    END LOOP;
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

CREATE FUNCTION grail_jobs.fold_batch(bid bigint) RETURNS void LANGUAGE plpgsql AS $$
DECLARE n bigint; failed_count bigint;
BEGIN
    WITH drained AS (
        DELETE FROM grail_jobs.batch_counts WHERE batch_id=bid AND remaining=0
        RETURNING resolved,failures
    )
    SELECT sum(resolved),sum(failures) INTO n,failed_count FROM drained;
    IF n IS NOT NULL THEN PERFORM grail_jobs.resolve_batch(bid,n,failed_count); END IF;
END
$$;

CREATE FUNCTION grail_jobs.count_batch_failure() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE left_in_bucket bigint;
BEGIN
    IF OLD.failed_at IS NULL AND NEW.failed_at IS NOT NULL THEN
        IF OLD.concurrency_key IS NOT NULL THEN
            PERFORM pg_advisory_xact_lock(hashtextextended(encode(OLD.concurrency_key,'hex'),1729));
        END IF;
        UPDATE grail_jobs.batch_counts SET remaining=remaining-1,resolved=resolved+1,failures=failures+1
        WHERE batch_id=OLD.batch_id AND bucket=OLD.id%16 RETURNING remaining INTO STRICT left_in_bucket;
        IF left_in_bucket=0 THEN PERFORM grail_jobs.fold_batch(OLD.batch_id); END IF;
    ELSIF OLD.failed_at IS NOT NULL AND NEW.failed_at IS NULL THEN
        NEW.batch_id := NULL;
    END IF;
    RETURN NEW;
END
$$;

CREATE FUNCTION grail_jobs.count_batch_delete() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE g record; left_in_bucket bigint; drained bigint[] := '{}';
BEGIN
    FOR g IN SELECT batch_id,id%16 AS bucket,count(*) AS n FROM deleted
             WHERE batch_id IS NOT NULL AND failed_at IS NULL
             GROUP BY batch_id,id%16 ORDER BY batch_id,id%16
    LOOP
        UPDATE grail_jobs.batch_counts c SET remaining=remaining-g.n,resolved=resolved+g.n
            WHERE c.batch_id=g.batch_id AND c.bucket=g.bucket RETURNING remaining INTO STRICT left_in_bucket;
        IF left_in_bucket=0 AND drained[array_length(drained,1)] IS DISTINCT FROM g.batch_id THEN
            drained := array_append(drained,g.batch_id);
        END IF;
    END LOOP;
    FOR g IN SELECT unnest(drained) AS bid LOOP
        PERFORM grail_jobs.fold_batch(g.bid);
    END LOOP;
    RETURN NULL;
END
$$;

DROP TRIGGER account_batch_insert ON grail_jobs.pending;
DROP TRIGGER batch_failure ON grail_jobs.pending;
DROP TRIGGER remove_batch_jobs ON grail_jobs.pending;
CREATE TRIGGER account_batch_insert AFTER INSERT ON grail_jobs.pending
    REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.count_batch_insert();
CREATE TRIGGER batch_failure BEFORE UPDATE OF failed_at ON grail_jobs.pending
    FOR EACH ROW WHEN (OLD.batch_id IS NOT NULL) EXECUTE FUNCTION grail_jobs.count_batch_failure();
CREATE TRIGGER remove_batch_jobs AFTER DELETE ON grail_jobs.pending
    REFERENCING OLD TABLE AS deleted FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.count_batch_delete();

---- create above / drop below ----

LOCK TABLE grail_jobs.pending,grail_jobs.batches IN ACCESS EXCLUSIVE MODE;
UPDATE grail_jobs.batches b SET pending=s.pending,failed=s.failed
FROM grail_jobs.batch_status s WHERE b.id=s.id AND b.finished_at IS NULL;
DROP TRIGGER account_batch_insert ON grail_jobs.pending;
DROP TRIGGER batch_failure ON grail_jobs.pending;
DROP TRIGGER remove_batch_jobs ON grail_jobs.pending;
CREATE TRIGGER account_batch_insert AFTER INSERT ON grail_jobs.pending
    REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.add_batch_jobs();
CREATE TRIGGER batch_failure BEFORE UPDATE OF failed_at ON grail_jobs.pending
    FOR EACH ROW WHEN (OLD.batch_id IS NOT NULL) EXECUTE FUNCTION grail_jobs.batch_failure();
CREATE TRIGGER remove_batch_jobs AFTER DELETE ON grail_jobs.pending
    REFERENCING OLD TABLE AS deleted FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.remove_batch_jobs();
DROP FUNCTION grail_jobs.count_batch_insert(),grail_jobs.count_batch_failure(),
    grail_jobs.count_batch_delete(),grail_jobs.fold_batch(bigint);
DROP VIEW grail_jobs.batch_status;
DROP TABLE grail_jobs.batch_counts;
