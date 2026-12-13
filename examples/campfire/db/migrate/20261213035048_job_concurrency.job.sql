-- From job (5)
ALTER TABLE grail_jobs.pending
    ADD COLUMN concurrency_key bytea,
    ADD COLUMN concurrency_limit integer,
    ADD COLUMN reservation_duration interval,
    ADD COLUMN discard_on_conflict boolean NOT NULL DEFAULT false,
    ADD COLUMN slot integer,
    ADD COLUMN reserved_until timestamptz,
    ADD COLUMN blocked boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT concurrency_settings CHECK (
        (concurrency_key IS NULL AND concurrency_limit IS NULL AND reservation_duration IS NULL
            AND NOT discard_on_conflict AND NOT blocked AND slot IS NULL)
        OR (concurrency_key IS NOT NULL AND octet_length(concurrency_key) = 32
            AND concurrency_limit IS NOT NULL AND concurrency_limit BETWEEN 1 AND 2147483646
            AND reservation_duration IS NOT NULL AND reservation_duration > interval '0'
            AND (claim_token IS NULL OR slot IS NOT NULL))),
    ADD CONSTRAINT concurrency_ownership CHECK (
        (slot IS NULL AND reserved_until IS NULL)
        OR (slot IS NOT NULL AND slot BETWEEN 1 AND concurrency_limit
            AND reserved_until IS NOT NULL AND NOT blocked AND failed_at IS NULL)),
    ADD CONSTRAINT blocked_waiting CHECK (NOT blocked OR (claim_token IS NULL AND failed_at IS NULL));

-- Keep blocked backlogs out of the worker's priority scan.
DROP INDEX grail_jobs.pending_priority;
CREATE INDEX pending_priority ON grail_jobs.pending(queue,priority,id)
    WHERE failed_at IS NULL AND (concurrency_key IS NULL OR slot IS NOT NULL);

-- A reservation belongs to the pending row. There is no shared counter
-- that a stale worker could increment after the slot has changed hands.
CREATE UNIQUE INDEX pending_slot ON grail_jobs.pending(concurrency_key,slot) WHERE slot IS NOT NULL;
CREATE INDEX pending_capacity ON grail_jobs.pending(concurrency_key,concurrency_limit) WHERE concurrency_key IS NOT NULL;
CREATE INDEX pending_waiting ON grail_jobs.pending(concurrency_key,priority,id)
    WHERE concurrency_key IS NOT NULL AND slot IS NULL AND failed_at IS NULL;
CREATE INDEX pending_admission ON grail_jobs.pending(concurrency_key,available_at)
    WHERE concurrency_key IS NOT NULL AND slot IS NULL AND NOT blocked AND failed_at IS NULL;
CREATE INDEX pending_dispatch ON grail_jobs.pending(queue,available_at,concurrency_key)
    WHERE concurrency_key IS NOT NULL AND slot IS NULL AND NOT blocked AND failed_at IS NULL;
CREATE INDEX pending_expiry ON grail_jobs.pending(
    (CASE WHEN claim_token IS NULL THEN reserved_until ELSE available_at END),concurrency_key)
    WHERE slot IS NOT NULL;
CREATE INDEX pending_blocked ON grail_jobs.pending(queue,concurrency_key) WHERE blocked;

-- Serialize admission for just this key. Colliding advisory hashes can only
-- delay unrelated work. The full key and unique index enforce ownership.
CREATE FUNCTION grail_jobs.dispatch(k bytea) RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    candidate_id bigint;
    free_slot integer;
    capacity integer;
    expired_id bigint;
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
            WHERE concurrency_key=k AND slot IS NULL AND failed_at IS NULL AND available_at<=instant
            ORDER BY priority,id LIMIT 1 FOR UPDATE SKIP LOCKED;
        EXIT WHEN NOT FOUND;
        -- Find the first gap without allocating a series proportional to the limit.
        SELECT min(s.n) INTO free_slot FROM (
            SELECT 1 AS n UNION ALL
            SELECT slot+1 FROM grail_jobs.pending WHERE concurrency_key=k AND slot IS NOT NULL
        ) s WHERE NOT EXISTS (SELECT FROM grail_jobs.pending p WHERE p.concurrency_key=k AND p.slot=s.n);

        IF free_slot > capacity THEN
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
        AND NOT blocked AND discard_on_conflict AND available_at<=instant;
    UPDATE grail_jobs.pending SET blocked=true WHERE concurrency_key=k AND slot IS NULL
        AND failed_at IS NULL AND NOT blocked AND available_at<=instant;
END
$$;

-- Insert and bulk deletion visit shared keys in the same order.
CREATE FUNCTION grail_jobs.admit_inserted() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE k bytea;
BEGIN
    FOR k IN SELECT DISTINCT concurrency_key FROM inserted WHERE concurrency_key IS NOT NULL
        ORDER BY concurrency_key
    LOOP
        PERFORM grail_jobs.dispatch(k);
    END LOOP;
    RETURN NULL;
END
$$;
CREATE TRIGGER admit_inserted AFTER INSERT ON grail_jobs.pending
    REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.admit_inserted();

CREATE FUNCTION grail_jobs.release_deleted() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE k bytea;
BEGIN
    FOR k IN SELECT DISTINCT concurrency_key FROM deleted WHERE slot IS NOT NULL ORDER BY concurrency_key
    LOOP
        PERFORM grail_jobs.dispatch(k);
    END LOOP;
    RETURN NULL;
END
$$;
CREATE TRIGGER release_deleted AFTER DELETE ON grail_jobs.pending
    REFERENCING OLD TABLE AS deleted FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.release_deleted();

CREATE FUNCTION grail_jobs.release_retry() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.slot := NULL;
    NEW.reserved_until := NULL;
    NEW.blocked := false;
    RETURN NEW;
END
$$;
CREATE TRIGGER release_retry BEFORE UPDATE OF failed_at ON grail_jobs.pending
    FOR EACH ROW WHEN (NEW.concurrency_key IS NOT NULL) EXECUTE FUNCTION grail_jobs.release_retry();

CREATE FUNCTION grail_jobs.dispatch_retry() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE k bytea;
BEGIN
    -- Multi-job retries may overlap on keys even when all job IDs differ.
    FOR k IN SELECT DISTINCT n.concurrency_key FROM updated n JOIN previous p USING (id)
        WHERE n.concurrency_key IS NOT NULL AND n.claim_token IS NULL AND NOT n.blocked
          AND (p.failed_at IS NOT NULL OR p.claim_token IS NOT NULL)
        ORDER BY n.concurrency_key
    LOOP
        PERFORM grail_jobs.dispatch(k);
    END LOOP;
    RETURN NULL;
END
$$;
CREATE TRIGGER dispatch_retry AFTER UPDATE ON grail_jobs.pending
    REFERENCING OLD TABLE AS previous NEW TABLE AS updated
    FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.dispatch_retry();

-- A poll advances due schedules and expired reservations even when the
-- original queue has stopped polling. Do not wait behind another dispatcher.
CREATE FUNCTION grail_jobs.dispatch_due(q text) RETURNS void LANGUAGE plpgsql AS $$
DECLARE k bytea;
BEGIN
    FOR k IN
        SELECT concurrency_key FROM grail_jobs.pending
        WHERE queue=q AND concurrency_key IS NOT NULL AND slot IS NULL AND NOT blocked
          AND failed_at IS NULL AND available_at<=statement_timestamp()
        UNION
        SELECT p.concurrency_key FROM grail_jobs.pending p WHERE p.slot IS NOT NULL AND
          (CASE WHEN p.claim_token IS NULL THEN p.reserved_until ELSE p.available_at END)<=statement_timestamp()
          AND EXISTS (SELECT FROM grail_jobs.pending w WHERE w.queue=q AND w.blocked AND w.concurrency_key=p.concurrency_key)
        ORDER BY 1
    LOOP
        IF pg_try_advisory_xact_lock(hashtextextended(encode(k,'hex'), 1729)) THEN
            PERFORM grail_jobs.dispatch(k);
        END IF;
    END LOOP;
END
$$;

-- Dispatch and claim in one round trip. Use a fresh time after promotion.
CREATE FUNCTION grail_jobs.claim(q text, token text, lease interval)
RETURNS TABLE(job_id bigint, attempt integer, body jsonb, counts jsonb) LANGUAGE plpgsql AS $$
DECLARE instant timestamptz;
BEGIN
    PERFORM grail_jobs.dispatch_due(q);
    instant := clock_timestamp();
    RETURN QUERY UPDATE grail_jobs.pending p SET claim_token=token,attempts=p.attempts+1,available_at=instant+lease
        WHERE p.id=(SELECT j.id FROM grail_jobs.pending j
            WHERE j.queue=q AND j.failed_at IS NULL AND j.available_at<=instant
              AND (j.concurrency_key IS NULL OR j.slot IS NOT NULL)
              AND NOT EXISTS (SELECT FROM grail_jobs.pauses WHERE queue=q)
            ORDER BY j.priority,j.id LIMIT 1 FOR UPDATE SKIP LOCKED)
        RETURNING p.id,p.attempts,p.payload,p.retry_counts;
END
$$;

---- create above / drop below ----

DO $$
BEGIN
    LOCK TABLE grail_jobs.pending IN ACCESS EXCLUSIVE MODE;
    IF EXISTS (SELECT FROM grail_jobs.pending WHERE concurrency_key IS NOT NULL) THEN
        RAISE EXCEPTION 'Resolve concurrency-limited jobs before rolling back';
    END IF;
END $$;
DROP TRIGGER admit_inserted ON grail_jobs.pending;
DROP TRIGGER release_deleted ON grail_jobs.pending;
DROP TRIGGER release_retry ON grail_jobs.pending;
DROP TRIGGER dispatch_retry ON grail_jobs.pending;
DROP FUNCTION grail_jobs.claim(text,text,interval);
DROP FUNCTION grail_jobs.admit_inserted(), grail_jobs.release_deleted(),
    grail_jobs.release_retry(), grail_jobs.dispatch_retry(), grail_jobs.dispatch_due(text), grail_jobs.dispatch(bytea);
CREATE INDEX pending_priority_old ON grail_jobs.pending(queue,priority,id) WHERE failed_at IS NULL;
DROP INDEX grail_jobs.pending_priority;
ALTER INDEX grail_jobs.pending_priority_old RENAME TO pending_priority;
ALTER TABLE grail_jobs.pending DROP COLUMN concurrency_key, DROP COLUMN concurrency_limit,
    DROP COLUMN reservation_duration, DROP COLUMN discard_on_conflict,
    DROP COLUMN slot, DROP COLUMN reserved_until, DROP COLUMN blocked;
