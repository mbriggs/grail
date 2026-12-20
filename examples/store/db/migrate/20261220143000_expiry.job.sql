-- From job (9)
CREATE OR REPLACE FUNCTION grail_jobs.dispatch_key(k bytea, one_waiter boolean) RETURNS TABLE(candidate_id bigint, candidate_queue text, released boolean)
    LANGUAGE plpgsql
    AS $$
DECLARE
    free_slot integer;
    capacity integer;
    occupied bigint;
    expired_ids bigint[];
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
        -- The latest enqueue can reduce capacity while higher-numbered
        -- slots are still occupied. A hole below the new limit is not
        -- proof that another reservation fits.
        IF occupied IS NULL THEN
            SELECT count(*) INTO occupied FROM grail_jobs.pending
                WHERE concurrency_key=k AND slot IS NOT NULL;
        END IF;
        IF occupied >= capacity THEN
            -- Transfer at most one expired reservation per key per call.
            EXIT WHEN transferred;
            transferred := true;
            -- A live lease supersedes the ready reservation timeout.
            -- Retire the excess and transfer one slot atomically. A partial
            -- eviction would be rolled back by try_release on a missed promotion.
            SELECT ARRAY(SELECT id FROM grail_jobs.pending
                WHERE concurrency_key=k AND slot IS NOT NULL AND
                (CASE WHEN claim_token IS NULL THEN reserved_until ELSE available_at END)<=instant
                ORDER BY slot LIMIT (occupied - capacity + 1) FOR UPDATE SKIP LOCKED)
                INTO expired_ids;
            IF cardinality(expired_ids) <= occupied - capacity THEN
                IF one_waiter THEN
                    released := false;
                    RETURN NEXT;
                END IF;
                EXIT;
            END IF;
            UPDATE grail_jobs.pending SET slot=NULL,reserved_until=NULL,blocked=true,claim_token=NULL
                WHERE id=ANY(expired_ids);
            occupied := capacity - 1;
        END IF;
        -- Find the first gap without allocating a series proportional to the limit.
        SELECT min(s.n) INTO free_slot FROM (
            SELECT 1 AS n UNION ALL
            SELECT slot+1 FROM grail_jobs.pending WHERE concurrency_key=k AND slot IS NOT NULL
        ) s WHERE NOT EXISTS (SELECT FROM grail_jobs.pending p WHERE p.concurrency_key=k AND p.slot=s.n);
        -- A waiter submitted before an increase may now occupy a slot
        -- above its original limit. Record the limit used for admission.
        UPDATE grail_jobs.pending SET slot=free_slot,concurrency_limit=capacity,
            reserved_until=instant+reservation_duration,
            available_at=CASE WHEN blocked THEN instant ELSE available_at END,blocked=false
            WHERE id=candidate_id;
        occupied := occupied + 1;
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

CREATE OR REPLACE FUNCTION grail_jobs.dispatch_key(k bytea, one_waiter boolean) RETURNS TABLE(candidate_id bigint, candidate_queue text, released boolean)
    LANGUAGE plpgsql
    AS $$
DECLARE
    free_slot integer;
    capacity integer;
    occupied bigint;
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
        -- The latest enqueue can reduce capacity while higher-numbered
        -- slots are still occupied. A hole below the new limit is not
        -- proof that another reservation fits.
        IF occupied IS NULL THEN
            SELECT count(*) INTO occupied FROM grail_jobs.pending
                WHERE concurrency_key=k AND slot IS NOT NULL;
        END IF;
        IF occupied >= capacity THEN
            -- Transfer at most one expired reservation per key per call.
            EXIT WHEN transferred;
            transferred := true;
            -- A live lease supersedes the ready reservation timeout.
            SELECT id INTO expired_id FROM grail_jobs.pending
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
            occupied := occupied - 1;
            EXIT WHEN occupied >= capacity;
        END IF;
        -- Find the first gap without allocating a series proportional to the limit.
        SELECT min(s.n) INTO free_slot FROM (
            SELECT 1 AS n UNION ALL
            SELECT slot+1 FROM grail_jobs.pending WHERE concurrency_key=k AND slot IS NOT NULL
        ) s WHERE NOT EXISTS (SELECT FROM grail_jobs.pending p WHERE p.concurrency_key=k AND p.slot=s.n);
        -- A waiter submitted before an increase may now occupy a slot
        -- above its original limit. Record the limit used for admission.
        UPDATE grail_jobs.pending SET slot=free_slot,concurrency_limit=capacity,
            reserved_until=instant+reservation_duration,
            available_at=CASE WHEN blocked THEN instant ELSE available_at END,blocked=false
            WHERE id=candidate_id;
        occupied := occupied + 1;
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
