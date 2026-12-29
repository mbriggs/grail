-- A job lost its turn if nobody started it in time, or if its worker died. It keeps its
-- available_at, so that the queue's waiting time goes on while another job has the turn.
ALTER TABLE grail_jobs.pending ADD COLUMN lost_turn boolean DEFAULT false NOT NULL;
CREATE INDEX pending_lost_turn ON grail_jobs.pending USING btree (concurrency_key, id) WHERE lost_turn;

-- A claim shows that workers are here, so what waited before is over. This covers older
-- workers too. It runs at the commit, since HandleTx keeps its transaction open while it
-- works, and other workers must be able to take these jobs until then. A job that another
-- transaction holds is about to change, so don't wait for it.
CREATE FUNCTION grail_jobs.forget_turns() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    UPDATE grail_jobs.pending SET lost_turn=false WHERE id IN (
        SELECT id FROM grail_jobs.pending WHERE concurrency_key=NEW.concurrency_key AND lost_turn
        ORDER BY id FOR UPDATE SKIP LOCKED);
    RETURN NULL;
END
$$;
CREATE CONSTRAINT TRIGGER forget_turns AFTER UPDATE OF claim_token ON grail_jobs.pending
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
    WHEN (new.claim_token IS NOT NULL AND new.concurrency_key IS NOT NULL AND new.claim_token IS DISTINCT FROM old.claim_token)
    EXECUTE FUNCTION grail_jobs.forget_turns();

CREATE OR REPLACE FUNCTION grail_jobs.dispatch_key(k bytea, one_waiter boolean, report_miss boolean) RETURNS TABLE(candidate_id bigint, candidate_queue text, released boolean)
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
            SELECT ARRAY(SELECT id FROM grail_jobs.pending
                WHERE concurrency_key=k AND slot IS NOT NULL AND
                (CASE WHEN claim_token IS NULL THEN reserved_until ELSE available_at END)<=instant
                ORDER BY slot LIMIT (occupied - capacity + 1) FOR UPDATE SKIP LOCKED)
                INTO expired_ids;
            IF cardinality(expired_ids) = 0 THEN
                -- Report the waiter to direct callers. Sweeps need an empty
                -- result so try_release can release locks on a missed promotion.
                IF one_waiter AND report_miss THEN
                    released := false;
                    RETURN NEXT;
                END IF;
                EXIT;
            END IF;
            UPDATE grail_jobs.pending SET slot=NULL,reserved_until=NULL,blocked=true,claim_token=NULL,lost_turn=true
                WHERE id=ANY(expired_ids);
            occupied := occupied - cardinality(expired_ids);
            -- Retiring excess slots is progress even if no waiter fits yet.
            IF occupied >= capacity THEN
                IF one_waiter THEN
                    released := false;
                    RETURN NEXT;
                END IF;
                EXIT;
            END IF;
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
            available_at=CASE WHEN NOT blocked THEN available_at WHEN lost_turn THEN least(available_at,instant)
                ELSE instant END,blocked=false,lost_turn=false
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

CREATE OR REPLACE FUNCTION grail_jobs.dispatch_key(k bytea, one_waiter boolean, report_miss boolean) RETURNS TABLE(candidate_id bigint, candidate_queue text, released boolean)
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
    waited timestamptz;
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
        waited := NULL;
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
            SELECT ARRAY(SELECT id FROM grail_jobs.pending
                WHERE concurrency_key=k AND slot IS NOT NULL AND
                (CASE WHEN claim_token IS NULL THEN reserved_until ELSE available_at END)<=instant
                ORDER BY slot LIMIT (occupied - capacity + 1) FOR UPDATE SKIP LOCKED)
                INTO expired_ids;
            IF cardinality(expired_ids) = 0 THEN
                -- Report the waiter to direct callers. Sweeps need an empty
                -- result so try_release can release locks on a missed promotion.
                IF one_waiter AND report_miss THEN
                    released := false;
                    RETURN NEXT;
                END IF;
                EXIT;
            END IF;
            -- Nobody started these, as in a paused queue. The next job of their queue could
            -- have started since then too, so its waiting time doesn't begin again.
            SELECT min(available_at) INTO waited FROM grail_jobs.pending
                WHERE id=ANY(expired_ids) AND claim_token IS NULL AND queue=candidate_queue;
            UPDATE grail_jobs.pending SET slot=NULL,reserved_until=NULL,blocked=true,claim_token=NULL
                WHERE id=ANY(expired_ids);
            occupied := occupied - cardinality(expired_ids);
            -- Retiring excess slots is progress even if no waiter fits yet.
            IF occupied >= capacity THEN
                IF one_waiter THEN
                    released := false;
                    RETURN NEXT;
                END IF;
                EXIT;
            END IF;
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
            available_at=CASE WHEN NOT blocked THEN available_at WHEN waited IS NULL THEN instant
                ELSE least(greatest(waited,available_at),instant) END,blocked=false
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

DROP TRIGGER forget_turns ON grail_jobs.pending;
DROP FUNCTION grail_jobs.forget_turns();
DROP INDEX grail_jobs.pending_lost_turn;
ALTER TABLE grail_jobs.pending DROP COLUMN lost_turn;
