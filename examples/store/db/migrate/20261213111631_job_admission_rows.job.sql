-- From job (21)
-- The limit row is the admission mutex. The insert trigger locks keys in
-- digest order before counters, including when a single COPY spans many keys.
LOCK TABLE grail_jobs.batches, grail_jobs.pending, grail_jobs.key_limits IN ACCESS EXCLUSIVE MODE;

DROP TRIGGER account_admission_limits ON grail_jobs.pending;
DROP TRIGGER batch_failure ON grail_jobs.pending;
-- Lock all departing keys together, before promoting any waiters.
ALTER TRIGGER release_limits ON grail_jobs.pending RENAME TO lock_deleted_limits;

ALTER FUNCTION grail_jobs.check_inserted_limits() RENAME TO check_inserted_limits_v20;
CREATE FUNCTION grail_jobs.check_inserted_limits() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (SELECT FROM inserted WHERE concurrency_key IS NOT NULL) THEN RETURN NULL; END IF;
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

ALTER FUNCTION grail_jobs.count_batch_failure() RENAME TO count_batch_failure_v20;
CREATE FUNCTION grail_jobs.count_batch_failure() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE left_in_bucket bigint;
BEGIN
    IF OLD.failed_at IS NULL AND NEW.failed_at IS NOT NULL THEN
        IF OLD.concurrency_key IS NOT NULL THEN
            PERFORM FROM grail_jobs.key_limits WHERE digest=OLD.concurrency_key FOR UPDATE;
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


CREATE TRIGGER account_admission_limits AFTER INSERT ON grail_jobs.pending
    REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.check_inserted_limits();
CREATE TRIGGER batch_failure BEFORE UPDATE OF failed_at ON grail_jobs.pending
    FOR EACH ROW WHEN (OLD.batch_id IS NOT NULL) EXECUTE FUNCTION grail_jobs.count_batch_failure();

ALTER FUNCTION grail_jobs.dispatch_key(bytea,boolean) RENAME TO dispatch_key_v20;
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
        SELECT l.capacity INTO capacity FROM grail_jobs.key_limits l WHERE digest=k FOR UPDATE SKIP LOCKED;
    ELSE
        SELECT l.capacity INTO capacity FROM grail_jobs.key_limits l WHERE digest=k FOR UPDATE;
    END IF;
    -- The last job may already have removed its key.
    IF NOT FOUND THEN RETURN; END IF;
    instant := clock_timestamp();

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

ALTER FUNCTION grail_jobs.dispatch_batch(text,integer) RENAME TO dispatch_batch_v20;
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
        SELECT concurrency_key, array_agg(id) AS ids FROM (
            SELECT id,concurrency_key FROM grail_jobs.pending
            WHERE queue=q AND concurrency_key IS NOT NULL AND admission_id IS NULL
              AND failed_at IS NULL AND available_at<=statement_timestamp()
            ORDER BY available_at,priority,id LIMIT batch_size FOR UPDATE SKIP LOCKED
        ) due GROUP BY concurrency_key ORDER BY concurrency_key
    LOOP
        PERFORM FROM grail_jobs.key_limits WHERE digest=batch.concurrency_key FOR UPDATE SKIP LOCKED;
        IF FOUND THEN
            UPDATE grail_jobs.pending SET admission_id=nextval('grail_jobs.admission_ids')
                WHERE id=ANY(batch.ids);
            processed := processed + cardinality(batch.ids);
            PERFORM grail_jobs.dispatch(batch.concurrency_key);
        END IF;
    END LOOP;

    -- Bound recovery independently so a constant stream of due jobs cannot
    -- starve waiters on an expired lease.
    FOR k IN
        SELECT DISTINCT p.concurrency_key FROM grail_jobs.pending p WHERE p.slot IS NOT NULL AND
          (CASE WHEN p.claim_token IS NULL THEN p.reserved_until ELSE p.available_at END)<=statement_timestamp()
          AND EXISTS (SELECT FROM grail_jobs.pending w WHERE w.queue=q AND w.blocked AND w.concurrency_key=p.concurrency_key)
        ORDER BY 1 LIMIT batch_size
    LOOP
        PERFORM FROM grail_jobs.key_limits WHERE digest=k FOR UPDATE SKIP LOCKED;
        IF FOUND THEN
            PERFORM grail_jobs.dispatch(k);
        END IF;
    END LOOP;
    RETURN processed;
END
$$;

ALTER FUNCTION grail_jobs.dispatch_batch(integer) RENAME TO dispatch_batch_v20;
CREATE FUNCTION grail_jobs.dispatch_batch(batch_size integer) RETURNS integer LANGUAGE plpgsql AS $$
DECLARE
    batch record;
    processed integer := 0;
BEGIN
    IF batch_size IS NULL OR batch_size < 1 THEN
        RAISE EXCEPTION 'Expected a positive batch size';
    END IF;
    -- Select a bounded page before grouping. A busy key cannot block
    -- another dispatcher, and each key uses the existing admission rules.
    FOR batch IN
        SELECT concurrency_key, array_agg(id) AS ids FROM (
            SELECT id,concurrency_key FROM grail_jobs.pending
            WHERE concurrency_key IS NOT NULL AND admission_id IS NULL
              AND failed_at IS NULL AND available_at<=statement_timestamp()
            ORDER BY available_at,priority,id LIMIT batch_size FOR UPDATE SKIP LOCKED
        ) due GROUP BY concurrency_key ORDER BY concurrency_key
    LOOP
        PERFORM FROM grail_jobs.key_limits WHERE digest=batch.concurrency_key FOR UPDATE SKIP LOCKED;
        IF FOUND THEN
            UPDATE grail_jobs.pending SET admission_id=nextval('grail_jobs.admission_ids')
                WHERE id=ANY(batch.ids);
            processed := processed + cardinality(batch.ids);
            PERFORM grail_jobs.dispatch(batch.concurrency_key);
        END IF;
    END LOOP;
    RETURN processed;
END
$$;

-- A callback runs while its batch is locked. NOWAIT handles visible keys.
-- An uncommitted first insert is invisible to SELECT but can block a unique
-- index check. Bound only this upsert and restore the caller's lock_timeout
-- automatically on return. A busy key defers the callback with SQLSTATE 55P03.
CREATE FUNCTION grail_jobs.reserve_callback_key(k bytea, n integer) RETURNS void
LANGUAGE plpgsql SET lock_timeout = '1ms' AS $$
BEGIN
    PERFORM FROM grail_jobs.key_limits WHERE digest=k FOR UPDATE NOWAIT;
    IF NOT FOUND THEN
        INSERT INTO grail_jobs.key_limits(digest,capacity) VALUES (k,n)
        ON CONFLICT(digest) DO UPDATE SET capacity=excluded.capacity WHERE false;
    END IF;
END
$$;

ALTER FUNCTION grail_jobs.enqueue_batch_callback(jsonb,jsonb) RENAME TO enqueue_batch_callback_v20;
CREATE FUNCTION grail_jobs.enqueue_batch_callback(cb jsonb,result jsonb) RETURNS void LANGUAGE plpgsql AS $$
DECLARE k bytea; inserted_key bytea;
BEGIN
    IF cb IS NULL THEN RETURN; END IF;
    IF cb ? 'Arguments' THEN
        result := result || jsonb_build_object('Arguments',cb->'Arguments');
    END IF;
    IF cb ? 'KeyDigest' THEN
        k := decode(cb->>'KeyDigest','hex');
        PERFORM grail_jobs.reserve_callback_key(k,(cb->>'Limit')::integer);
    END IF;
    INSERT INTO grail_jobs.pending(queue,payload,environment,priority,available_at,
        concurrency_key,concurrency_limit,reservation_duration,discard_on_conflict)
    VALUES(cb->>'Queue',result,cb->'Environment',(cb->>'Priority')::integer,
           coalesce((cb->>'At')::timestamptz,clock_timestamp()),
           k,(cb->>'Limit')::integer,((cb->>'Micros')||' microseconds')::interval,
           coalesce((cb->>'Discard')::boolean,false))
    RETURNING concurrency_key INTO inserted_key;
    -- An application BEFORE INSERT trigger may suppress or redirect the
    -- callback. In that case no deletion trigger frees the reserved key.
    IF k IS NOT NULL AND inserted_key IS DISTINCT FROM k THEN
        DELETE FROM grail_jobs.key_limits WHERE digest=k
            AND NOT EXISTS (SELECT FROM grail_jobs.pending WHERE concurrency_key=k);
    END IF;
END
$$;

---- create above / drop below ----

LOCK TABLE grail_jobs.batches, grail_jobs.pending, grail_jobs.key_limits IN ACCESS EXCLUSIVE MODE;
DROP TRIGGER account_admission_limits ON grail_jobs.pending;
DROP TRIGGER batch_failure ON grail_jobs.pending;
ALTER TRIGGER lock_deleted_limits ON grail_jobs.pending RENAME TO release_limits;
DROP FUNCTION grail_jobs.check_inserted_limits();
ALTER FUNCTION grail_jobs.check_inserted_limits_v20() RENAME TO check_inserted_limits;
DROP FUNCTION grail_jobs.count_batch_failure();
ALTER FUNCTION grail_jobs.count_batch_failure_v20() RENAME TO count_batch_failure;
DROP FUNCTION grail_jobs.dispatch_key(bytea,boolean);
ALTER FUNCTION grail_jobs.dispatch_key_v20(bytea,boolean) RENAME TO dispatch_key;
DROP FUNCTION grail_jobs.dispatch_batch(text,integer);
ALTER FUNCTION grail_jobs.dispatch_batch_v20(text,integer) RENAME TO dispatch_batch;
DROP FUNCTION grail_jobs.dispatch_batch(integer);
ALTER FUNCTION grail_jobs.dispatch_batch_v20(integer) RENAME TO dispatch_batch;
DROP FUNCTION grail_jobs.enqueue_batch_callback(jsonb,jsonb);
ALTER FUNCTION grail_jobs.enqueue_batch_callback_v20(jsonb,jsonb) RENAME TO enqueue_batch_callback;
DROP FUNCTION grail_jobs.reserve_callback_key(bytea,integer);

CREATE TRIGGER account_admission_limits AFTER INSERT ON grail_jobs.pending
    REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.check_inserted_limits();
CREATE TRIGGER batch_failure BEFORE UPDATE OF failed_at ON grail_jobs.pending
    FOR EACH ROW WHEN (OLD.batch_id IS NOT NULL) EXECUTE FUNCTION grail_jobs.count_batch_failure();
