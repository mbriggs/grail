-- From job (27)
CREATE OR REPLACE FUNCTION grail_jobs.poll(q text, token text, lease interval, batch_size integer)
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
              -- Probe pending_ready once before walking priority order.
              -- A due row may still be blocked, paused or locked.
              AND (SELECT min(d.available_at) FROM grail_jobs.pending d
                   WHERE d.queue=q AND d.failed_at IS NULL)<=instant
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

CREATE OR REPLACE FUNCTION grail_jobs.poll(q text, token text, lease interval, batch_size integer)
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
