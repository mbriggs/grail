-- From job (11)
-- Admission and maintenance must use the same lock, slot order and lease
-- fencing. Maintenance tries one blocked job and leaves new schedules alone.
ALTER FUNCTION grail_jobs.dispatch(bytea) RENAME TO dispatch_v6;

CREATE FUNCTION grail_jobs.dispatch_key(k bytea, one_waiter boolean)
RETURNS TABLE(candidate_id bigint, candidate_queue text, released boolean)
LANGUAGE plpgsql AS $$
DECLARE
    free_slot integer;
    capacity integer;
    expired_id bigint;
    transferred boolean := false;
    instant timestamptz;
BEGIN
    IF one_waiter THEN
        IF NOT pg_try_advisory_xact_lock(hashtextextended(encode(k,'hex'),1729)) THEN
            RETURN;
        END IF;
    ELSE
        PERFORM pg_advisory_xact_lock(hashtextextended(encode(k,'hex'),1729));
    END IF;
    instant := clock_timestamp();
    SELECT min(concurrency_limit) INTO capacity FROM grail_jobs.pending WHERE concurrency_key=k;
    IF capacity <> (SELECT max(concurrency_limit) FROM grail_jobs.pending WHERE concurrency_key=k) THEN
        RAISE EXCEPTION 'Inconsistent concurrency limits for a shared job key';
    END IF;

    LOOP
        SELECT id,queue INTO candidate_id,candidate_queue FROM grail_jobs.pending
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
        END IF;
    END LOOP;

    IF one_waiter THEN RETURN; END IF;
    DELETE FROM grail_jobs.pending WHERE concurrency_key=k AND slot IS NULL AND failed_at IS NULL
        AND admission_id IS NOT NULL AND NOT blocked AND discard_on_conflict AND available_at<=instant;
    UPDATE grail_jobs.pending SET blocked=true WHERE concurrency_key=k AND slot IS NULL
        AND failed_at IS NULL AND admission_id IS NOT NULL AND NOT blocked AND available_at<=instant;
END
$$;

CREATE FUNCTION grail_jobs.dispatch(k bytea) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    PERFORM grail_jobs.dispatch_key(k,false);
END
$$;

---- create above / drop below ----

DROP FUNCTION grail_jobs.dispatch(bytea);
DROP FUNCTION grail_jobs.dispatch_key(bytea,boolean);
ALTER FUNCTION grail_jobs.dispatch_v6(bytea) RENAME TO dispatch;
