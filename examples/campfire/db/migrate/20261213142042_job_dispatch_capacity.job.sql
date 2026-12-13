-- From job (23)
-- Failure callbacks must see the member's released slot. A BEFORE trigger
-- still sees the old row in the table, regardless of trigger name order.
-- Replay still needs a BEFORE trigger to detach the job from its old batch.
DROP TRIGGER batch_failure ON grail_jobs.pending;
CREATE TRIGGER batch_replay BEFORE UPDATE OF failed_at ON grail_jobs.pending
    FOR EACH ROW WHEN (OLD.batch_id IS NOT NULL AND OLD.failed_at IS NOT NULL AND NEW.failed_at IS NULL)
    EXECUTE FUNCTION grail_jobs.count_batch_failure();
CREATE TRIGGER batch_failure AFTER UPDATE OF failed_at ON grail_jobs.pending
    FOR EACH ROW WHEN (OLD.batch_id IS NOT NULL AND OLD.failed_at IS NULL AND NEW.failed_at IS NOT NULL)
    EXECUTE FUNCTION grail_jobs.count_batch_failure();

ALTER FUNCTION grail_jobs.dispatch_batch(text,integer) RENAME TO dispatch_batch_v22;
ALTER FUNCTION grail_jobs.dispatch_batch(integer) RENAME TO dispatch_batch_v22;

-- NULL queue selects a global page. SKIP LOCKED applies to both the capacity
-- row and the job before LIMIT, so a locked key cannot fill the page.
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
            SELECT p.id,p.concurrency_key
            FROM grail_jobs.key_limits l JOIN grail_jobs.pending p ON p.concurrency_key=l.digest
            WHERE (q IS NULL OR p.queue=q) AND p.admission_id IS NULL
              AND p.failed_at IS NULL AND p.available_at<=statement_timestamp()
            ORDER BY p.available_at,p.priority,p.id LIMIT batch_size FOR UPDATE OF l,p SKIP LOCKED
        ) due GROUP BY concurrency_key ORDER BY concurrency_key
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
ALTER FUNCTION grail_jobs.dispatch_batch_v22(integer) RENAME TO dispatch_batch;
ALTER FUNCTION grail_jobs.dispatch_batch_v22(text,integer) RENAME TO dispatch_batch;

DROP TRIGGER batch_replay ON grail_jobs.pending;
DROP TRIGGER batch_failure ON grail_jobs.pending;
CREATE TRIGGER batch_failure BEFORE UPDATE OF failed_at ON grail_jobs.pending
    FOR EACH ROW WHEN (OLD.batch_id IS NOT NULL) EXECUTE FUNCTION grail_jobs.count_batch_failure();
