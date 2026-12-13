-- From job (22)
-- Only observed operations collect automatic releases. Direct release and
-- sweep callers already get their results from dispatch_key's return rows.
-- Lazily create the session-local journal on the first promotion. Its writes
-- follow savepoint rollbacks and never outlive the current transaction.
CREATE FUNCTION grail_jobs.record_promotion(k bytea, jid bigint, q text) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    IF to_regclass('pg_temp.grail_job_promotions') IS NULL THEN
        CREATE TEMP TABLE grail_job_promotions (
            ordinal bigint GENERATED ALWAYS AS IDENTITY,
            digest bytea NOT NULL,
            job_id bigint NOT NULL,
            queue text NOT NULL
        ) ON COMMIT DELETE ROWS;
    END IF;
    INSERT INTO pg_temp.grail_job_promotions(digest,job_id,queue) VALUES (k,jid,q);
END
$$;

CREATE FUNCTION grail_jobs.drain_promotions()
RETURNS TABLE(digest bytea, job_id bigint, queue text) LANGUAGE plpgsql AS $$
BEGIN
    PERFORM set_config('grail_jobs.capture_promotions','off',true);
    IF to_regclass('pg_temp.grail_job_promotions') IS NOT NULL THEN
        RETURN QUERY WITH taken AS (
            DELETE FROM pg_temp.grail_job_promotions RETURNING *
        ) SELECT t.digest,t.job_id,t.queue FROM taken t ORDER BY t.ordinal;
    END IF;
END
$$;

ALTER FUNCTION grail_jobs.dispatch_key(bytea,boolean) RENAME TO dispatch_key_v21;
CREATE FUNCTION grail_jobs.dispatch_key(k bytea, one_waiter boolean)
RETURNS TABLE(candidate_id bigint, candidate_queue text, released boolean)
LANGUAGE plpgsql AS $$
DECLARE
    free_slot integer;
    capacity integer;
    expired_id bigint;
    transferred boolean := false;
    was_blocked boolean;
    instant timestamptz;
BEGIN
    IF one_waiter THEN
        SELECT l.capacity INTO capacity FROM grail_jobs.key_limits l WHERE digest=k FOR UPDATE SKIP LOCKED;
    ELSE
        SELECT l.capacity INTO capacity FROM grail_jobs.key_limits l WHERE digest=k FOR UPDATE;
    END IF;
    -- The last job may already have removed its key.
    IF NOT FOUND THEN RETURN; END IF;
    instant := clock_timestamp();

    LOOP
        SELECT id,queue,blocked INTO candidate_id,candidate_queue,was_blocked FROM grail_jobs.pending
            WHERE concurrency_key=k AND slot IS NULL AND failed_at IS NULL AND admission_id IS NOT NULL AND available_at<=instant
            AND (NOT one_waiter OR blocked)
            ORDER BY priority,id LIMIT 1 FOR UPDATE SKIP LOCKED;
        EXIT WHEN NOT FOUND;
        -- Find the first gap without allocating a series proportional to the limit.
        SELECT min(s.n) INTO free_slot FROM (
            SELECT 1 AS n UNION ALL
            SELECT slot+1 FROM grail_jobs.pending WHERE concurrency_key=k AND slot IS NOT NULL
        ) s WHERE NOT EXISTS (SELECT FROM grail_jobs.pending p WHERE p.concurrency_key=k AND p.slot=s.n);

        IF free_slot > capacity THEN
            -- Transfer at most one expired reservation per key per call.
            EXIT WHEN transferred;
            transferred := true;
            -- A live lease supersedes the ready reservation timeout.
            SELECT id,slot INTO expired_id,free_slot FROM grail_jobs.pending
                WHERE concurrency_key=k AND slot IS NOT NULL AND
                (CASE WHEN claim_token IS NULL THEN reserved_until ELSE available_at END)<=instant
                ORDER BY slot LIMIT 1 FOR UPDATE SKIP LOCKED;
            IF NOT FOUND THEN
                IF one_waiter THEN
                    released := false;
                    RETURN NEXT;
                END IF;
                EXIT;
            END IF;
            UPDATE grail_jobs.pending SET slot=NULL,reserved_until=NULL,blocked=true,claim_token=NULL
                WHERE id=expired_id;
        END IF;
        UPDATE grail_jobs.pending SET slot=free_slot,reserved_until=instant+reservation_duration,
            available_at=CASE WHEN blocked THEN instant ELSE available_at END,blocked=false
            WHERE id=candidate_id;
        IF one_waiter THEN
            released := true;
            RETURN NEXT;
            RETURN;
        ELSIF was_blocked AND current_setting('grail_jobs.capture_promotions',true)='on' THEN
            PERFORM grail_jobs.record_promotion(k,candidate_id,candidate_queue);
        END IF;
    END LOOP;

    IF one_waiter THEN RETURN; END IF;
    DELETE FROM grail_jobs.pending WHERE concurrency_key=k AND slot IS NULL AND failed_at IS NULL
        AND admission_id IS NOT NULL AND NOT blocked AND discard_on_conflict AND available_at<=instant;
    UPDATE grail_jobs.pending SET blocked=true WHERE concurrency_key=k AND slot IS NULL
        AND failed_at IS NULL AND admission_id IS NOT NULL AND NOT blocked AND available_at<=instant;
END
$$;

---- create above / drop below ----

DROP FUNCTION grail_jobs.dispatch_key(bytea,boolean);
ALTER FUNCTION grail_jobs.dispatch_key_v21(bytea,boolean) RENAME TO dispatch_key;
DROP FUNCTION grail_jobs.record_promotion(bytea,bigint,text),grail_jobs.drain_promotions();
