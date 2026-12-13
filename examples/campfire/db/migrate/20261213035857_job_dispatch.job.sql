-- From job (6)
-- A job ID survives retries and promotion. Give each admission a fresh
-- sequence number so an earlier clear operation cannot consume a later one.
CREATE SEQUENCE grail_jobs.admission_ids;
ALTER TABLE grail_jobs.pending ADD COLUMN admission_id bigint;
ALTER SEQUENCE grail_jobs.admission_ids OWNED BY grail_jobs.pending.admission_id;
UPDATE grail_jobs.pending SET admission_id=nextval('grail_jobs.admission_ids')
    WHERE failed_at IS NULL AND (concurrency_key IS NULL OR slot IS NOT NULL OR blocked);

CREATE FUNCTION grail_jobs.identify_admission() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.failed_at IS NOT NULL OR (NEW.concurrency_key IS NOT NULL AND NEW.slot IS NULL
            AND NOT NEW.blocked AND NEW.available_at > clock_timestamp()) THEN
        NEW.admission_id := NULL;
    ELSE
        NEW.admission_id := nextval('grail_jobs.admission_ids');
    END IF;
    RETURN NEW;
END
$$;
-- Run after release_retry has cleared any old slot.
CREATE TRIGGER track_admission BEFORE INSERT OR UPDATE OF failed_at,slot ON grail_jobs.pending
    FOR EACH ROW EXECUTE FUNCTION grail_jobs.identify_admission();

CREATE INDEX pending_clear ON grail_jobs.pending(queue,admission_id)
    WHERE failed_at IS NULL AND claim_token IS NULL AND (concurrency_key IS NULL OR slot IS NOT NULL);
DROP INDEX grail_jobs.pending_dispatch;
CREATE INDEX pending_dispatch ON grail_jobs.pending(queue,available_at,priority,id)
    WHERE concurrency_key IS NOT NULL AND admission_id IS NULL AND failed_at IS NULL;
DROP INDEX grail_jobs.pending_waiting;
CREATE INDEX pending_waiting ON grail_jobs.pending(concurrency_key,priority,id)
    WHERE concurrency_key IS NOT NULL AND slot IS NULL AND failed_at IS NULL AND admission_id IS NOT NULL;
DROP INDEX grail_jobs.pending_admission;
CREATE INDEX pending_admission ON grail_jobs.pending(concurrency_key,available_at)
    WHERE concurrency_key IS NOT NULL AND slot IS NULL AND NOT blocked AND failed_at IS NULL AND admission_id IS NOT NULL;

-- Keep the previous functions intact for downgrade.
ALTER FUNCTION grail_jobs.dispatch(bytea) RENAME TO dispatch_v5;
ALTER FUNCTION grail_jobs.dispatch_due(text) RENAME TO dispatch_due_v5;

CREATE FUNCTION grail_jobs.dispatch(k bytea) RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    candidate_id bigint;
    free_slot integer;
    capacity integer;
    expired_id bigint;
    transferred boolean := false;
    instant timestamptz;
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended(encode(k,'hex'), 1729));
    instant := clock_timestamp();
    SELECT min(concurrency_limit) INTO capacity FROM grail_jobs.pending WHERE concurrency_key=k;
    IF capacity <> (SELECT max(concurrency_limit) FROM grail_jobs.pending WHERE concurrency_key=k) THEN
        RAISE EXCEPTION 'Inconsistent concurrency limits for a shared job key';
    END IF;

    LOOP
        SELECT id INTO candidate_id FROM grail_jobs.pending
            WHERE concurrency_key=k AND slot IS NULL AND failed_at IS NULL AND admission_id IS NOT NULL AND available_at<=instant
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
            EXIT WHEN NOT FOUND;
            UPDATE grail_jobs.pending SET slot=NULL,reserved_until=NULL,blocked=true,claim_token=NULL
                WHERE id=expired_id;
        END IF;
        UPDATE grail_jobs.pending SET slot=free_slot,reserved_until=instant+reservation_duration,
            available_at=CASE WHEN blocked THEN instant ELSE available_at END,blocked=false
            WHERE id=candidate_id;
    END LOOP;

    DELETE FROM grail_jobs.pending WHERE concurrency_key=k AND slot IS NULL AND failed_at IS NULL
        AND admission_id IS NOT NULL AND NOT blocked AND discard_on_conflict AND available_at<=instant;
    UPDATE grail_jobs.pending SET blocked=true WHERE concurrency_key=k AND slot IS NULL
        AND failed_at IS NULL AND admission_id IS NOT NULL AND NOT blocked AND available_at<=instant;
END
$$;

-- Limit before grouping. A single high-volume key must not turn a bounded
-- dispatch into an unbounded update. Lock shared keys in canonical order.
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
        IF pg_try_advisory_xact_lock(hashtextextended(encode(batch.concurrency_key,'hex'),1729)) THEN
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
        IF pg_try_advisory_xact_lock(hashtextextended(encode(k,'hex'),1729)) THEN
            PERFORM grail_jobs.dispatch(k);
        END IF;
    END LOOP;
    RETURN processed;
END
$$;

-- Older consumers call the original three-argument claim function.
CREATE FUNCTION grail_jobs.dispatch_due(q text) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    PERFORM grail_jobs.dispatch_batch(q,500);
END
$$;

CREATE FUNCTION grail_jobs.poll(q text, token text, lease interval, batch_size integer)
RETURNS TABLE(job_id bigint, attempt integer, body jsonb, counts jsonb) LANGUAGE plpgsql AS $$
DECLARE
    instant timestamptz;
    processed integer;
BEGIN
    processed := grail_jobs.dispatch_batch(q,batch_size);
    instant := clock_timestamp();
    RETURN QUERY UPDATE grail_jobs.pending p SET claim_token=token,attempts=p.attempts+1,available_at=instant+lease
        WHERE p.id=(SELECT j.id FROM grail_jobs.pending j
            WHERE j.queue=q AND j.failed_at IS NULL AND j.available_at<=instant
              AND (j.concurrency_key IS NULL OR j.slot IS NOT NULL)
              AND NOT EXISTS (SELECT FROM grail_jobs.pauses WHERE queue=q)
            ORDER BY j.priority,j.id LIMIT 1 FOR UPDATE SKIP LOCKED)
        RETURNING p.id,p.attempts,p.payload,p.retry_counts;
    -- A full page may contain only blocked or discarded jobs. Signal the
    -- caller to commit this batch and poll again before declaring idle.
    IF NOT FOUND AND processed=batch_size THEN
        RETURN QUERY SELECT NULL::bigint,0,NULL::jsonb,NULL::jsonb;
    END IF;
END
$$;

---- create above / drop below ----

DROP FUNCTION grail_jobs.poll(text,text,interval,integer);
DROP FUNCTION grail_jobs.dispatch_due(text);
DROP FUNCTION grail_jobs.dispatch_batch(text,integer);
DROP FUNCTION grail_jobs.dispatch(bytea);
ALTER FUNCTION grail_jobs.dispatch_v5(bytea) RENAME TO dispatch;
ALTER FUNCTION grail_jobs.dispatch_due_v5(text) RENAME TO dispatch_due;
DROP TRIGGER track_admission ON grail_jobs.pending;
DROP FUNCTION grail_jobs.identify_admission();
ALTER TABLE grail_jobs.pending DROP COLUMN admission_id;
CREATE INDEX pending_waiting ON grail_jobs.pending(concurrency_key,priority,id)
    WHERE concurrency_key IS NOT NULL AND slot IS NULL AND failed_at IS NULL;
CREATE INDEX pending_admission ON grail_jobs.pending(concurrency_key,available_at)
    WHERE concurrency_key IS NOT NULL AND slot IS NULL AND NOT blocked AND failed_at IS NULL;
CREATE INDEX pending_dispatch ON grail_jobs.pending(queue,available_at,concurrency_key)
    WHERE concurrency_key IS NOT NULL AND slot IS NULL AND NOT blocked AND failed_at IS NULL;
