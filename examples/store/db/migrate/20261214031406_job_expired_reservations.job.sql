-- From job (26)
-- Losing a race for either job row must not pin the capacity row while
-- we look for a different key. Roll back only that unsuccessful attempt.
CREATE FUNCTION grail_jobs.try_release(k bytea)
RETURNS TABLE(jid bigint, queue_name text) LANGUAGE plpgsql ROWS 1 AS $$
DECLARE
    missed boolean := false;
BEGIN
    SELECT candidate_id,candidate_queue INTO jid,queue_name
    FROM grail_jobs.dispatch_key(k,true) WHERE released;
    IF NOT FOUND THEN
        missed := true;
        RAISE SQLSTATE 'GB003';
    END IF;
    RETURN NEXT;
EXCEPTION WHEN SQLSTATE 'GB003' THEN
    IF NOT missed THEN RAISE; END IF;
END
$$;

CREATE OR REPLACE FUNCTION grail_jobs.dispatch_batch(q text, batch_size integer) RETURNS integer LANGUAGE plpgsql AS $$
DECLARE
    batch record;
    processed integer := 0;
    promotion record;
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

    -- Select keys without taking locks. try_release rechecks the lease
    -- and locks the key and both jobs before spending a place on the page.
    FOR promotion IN
        WITH expired AS MATERIALIZED (
            SELECT DISTINCT p.concurrency_key FROM grail_jobs.pending p
            WHERE p.slot IS NOT NULL AND
              (CASE WHEN p.claim_token IS NULL THEN p.reserved_until ELSE p.available_at END)<=statement_timestamp()
              AND CASE WHEN $1 IS NULL THEN
                EXISTS (SELECT FROM grail_jobs.pending w WHERE w.blocked AND w.concurrency_key=p.concurrency_key)
              ELSE
                EXISTS (SELECT FROM grail_jobs.pending w WHERE w.blocked AND w.queue=$1 AND w.concurrency_key=p.concurrency_key)
              END
            ORDER BY p.concurrency_key
        )
        SELECT e.concurrency_key,r.* FROM expired e
        CROSS JOIN LATERAL grail_jobs.try_release(e.concurrency_key) r LIMIT $2
    LOOP
        IF current_setting('grail_jobs.capture_promotions',true)='on' THEN
            PERFORM grail_jobs.record_promotion(promotion.concurrency_key,promotion.jid,promotion.queue_name);
        END IF;
    END LOOP;
    RETURN processed;
END
$$;

---- create above / drop below ----

CREATE OR REPLACE FUNCTION grail_jobs.dispatch_batch(q text, batch_size integer) RETURNS integer LANGUAGE plpgsql AS $$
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

DROP FUNCTION grail_jobs.try_release(bytea);
