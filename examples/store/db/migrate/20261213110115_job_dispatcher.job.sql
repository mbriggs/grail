-- From job (19)
ALTER TABLE grail_jobs.processes ADD COLUMN dispatcher jsonb;

-- Workers use pending_dispatch for one queue. A dedicated dispatcher needs
-- the earliest due jobs across all queues, including queues without workers.
CREATE INDEX pending_global_dispatch ON grail_jobs.pending(available_at,priority,id)
    WHERE concurrency_key IS NOT NULL AND admission_id IS NULL AND failed_at IS NULL;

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
        IF pg_try_advisory_xact_lock(hashtextextended(encode(batch.concurrency_key,'hex'),1729)) THEN
            UPDATE grail_jobs.pending SET admission_id=nextval('grail_jobs.admission_ids')
                WHERE id=ANY(batch.ids);
            processed := processed + cardinality(batch.ids);
            PERFORM grail_jobs.dispatch(batch.concurrency_key);
        END IF;
    END LOOP;
    RETURN processed;
END
$$;

---- create above / drop below ----

DO $$
BEGIN
    LOCK TABLE grail_jobs.processes IN ACCESS EXCLUSIVE MODE;
    IF EXISTS (SELECT FROM grail_jobs.processes WHERE kind='dispatcher' AND expires_at>clock_timestamp()) THEN
        RAISE EXCEPTION 'stop dispatchers before rolling back dispatcher support';
    END IF;
END
$$;
DROP FUNCTION grail_jobs.dispatch_batch(integer);
DROP INDEX grail_jobs.pending_global_dispatch;
ALTER TABLE grail_jobs.processes DROP COLUMN dispatcher;
