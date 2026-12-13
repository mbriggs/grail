-- From job (24)
-- Keep queue equality visible in a generic cached plan. A single query
-- with an optional queue filter can scan every other queue on idle polls.
CREATE FUNCTION grail_jobs.dispatch_page(text,integer)
RETURNS TABLE(id bigint, concurrency_key bytea) LANGUAGE plpgsql AS $$
BEGIN
    IF $1 IS NULL THEN
        RETURN QUERY
        SELECT p.id,p.concurrency_key
        FROM grail_jobs.key_limits l JOIN grail_jobs.pending p ON p.concurrency_key=l.digest
        WHERE p.concurrency_key IS NOT NULL AND p.admission_id IS NULL
          AND p.failed_at IS NULL AND p.available_at<=statement_timestamp()
        ORDER BY p.available_at,p.priority,p.id LIMIT $2 FOR UPDATE OF l,p SKIP LOCKED;
    ELSE
        RETURN QUERY
        SELECT p.id,p.concurrency_key
        FROM grail_jobs.key_limits l JOIN grail_jobs.pending p ON p.concurrency_key=l.digest
        WHERE p.queue=$1 AND p.concurrency_key IS NOT NULL AND p.admission_id IS NULL
          AND p.failed_at IS NULL AND p.available_at<=statement_timestamp()
        ORDER BY p.available_at,p.priority,p.id LIMIT $2 FOR UPDATE OF l,p SKIP LOCKED;
    END IF;
END
$$;

ALTER FUNCTION grail_jobs.dispatch_batch(text,integer) RENAME TO dispatch_batch_v23;
ALTER FUNCTION grail_jobs.dispatch_batch(integer) RENAME TO dispatch_batch_v23;

CREATE FUNCTION grail_jobs.dispatch_batch(q text, batch_size integer) RETURNS integer LANGUAGE plpgsql AS $$
DECLARE
    batch record;
    processed integer := 0;
    k bytea;
BEGIN
    IF batch_size IS NULL OR batch_size < 1 THEN
        RAISE EXCEPTION 'Expected a positive batch size';
    END IF;
    FOR batch IN
        SELECT concurrency_key, array_agg(id) AS ids
        FROM grail_jobs.dispatch_page(q,batch_size)
        GROUP BY concurrency_key ORDER BY concurrency_key
    LOOP
        UPDATE grail_jobs.pending SET admission_id=nextval('grail_jobs.admission_ids')
            WHERE id=ANY(batch.ids);
        processed := processed + cardinality(batch.ids);
        PERFORM grail_jobs.dispatch(batch.concurrency_key);
    END LOOP;

    -- Give expired owners a separate budget even under a steady backlog.
    FOR k IN
        SELECT l.digest FROM grail_jobs.key_limits l
        JOIN (
            SELECT DISTINCT p.concurrency_key FROM grail_jobs.pending p
            WHERE p.slot IS NOT NULL AND
              (CASE WHEN p.claim_token IS NULL THEN p.reserved_until ELSE p.available_at END)<=statement_timestamp()
              AND EXISTS (SELECT FROM grail_jobs.pending w WHERE w.blocked
                AND (q IS NULL OR w.queue=q) AND w.concurrency_key=p.concurrency_key)
        ) expired ON expired.concurrency_key=l.digest
        ORDER BY l.digest LIMIT batch_size FOR UPDATE OF l SKIP LOCKED
    LOOP
        PERFORM grail_jobs.dispatch(k);
    END LOOP;
    RETURN processed;
END
$$;

CREATE FUNCTION grail_jobs.dispatch_batch(batch_size integer) RETURNS integer LANGUAGE sql AS $$
    SELECT grail_jobs.dispatch_batch(NULL::text,batch_size)
$$;

---- create above / drop below ----

DROP FUNCTION grail_jobs.dispatch_batch(integer), grail_jobs.dispatch_batch(text,integer);
ALTER FUNCTION grail_jobs.dispatch_batch_v23(integer) RENAME TO dispatch_batch;
ALTER FUNCTION grail_jobs.dispatch_batch_v23(text,integer) RENAME TO dispatch_batch;
DROP FUNCTION grail_jobs.dispatch_page(text,integer);
