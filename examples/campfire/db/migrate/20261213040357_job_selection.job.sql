CREATE INDEX pending_global_priority ON grail_jobs.pending(priority,id)
    WHERE failed_at IS NULL AND (concurrency_key IS NULL OR slot IS NOT NULL);

-- Only claim queues with a registered decoder. Explicit lists respect queue
-- order. Global selection locks just the winner, skipping busy rows.
CREATE FUNCTION grail_jobs.poll_selected(names text[], sizes integer[], global_priority boolean,
    token text, lease interval)
RETURNS TABLE(selected text, job_id bigint, attempt integer, body jsonb, counts jsonb)
LANGUAGE plpgsql AS $$
DECLARE
    i integer;
    instant timestamptz;
    more boolean := false;
BEGIN
    FOR i IN 1..cardinality(names) LOOP
        IF NOT global_priority OR cardinality(names)=1 THEN
            RETURN QUERY SELECT names[i], p.* FROM grail_jobs.poll(names[i],token,lease,sizes[i]) p;
            IF FOUND THEN RETURN; END IF;
        ELSIF grail_jobs.dispatch_batch(names[i],sizes[i])=sizes[i] THEN
            more := true;
        END IF;
    END LOOP;
    IF NOT global_priority OR cardinality(names)=1 THEN RETURN; END IF;

    instant := clock_timestamp();
    RETURN QUERY UPDATE grail_jobs.pending p
        SET claim_token=token,attempts=p.attempts+1,available_at=instant+lease
        WHERE p.id=(SELECT j.id FROM grail_jobs.pending j
            WHERE j.queue=ANY(names) AND j.failed_at IS NULL AND j.available_at<=instant
              AND (j.concurrency_key IS NULL OR j.slot IS NOT NULL)
              AND j.queue <> ALL(ARRAY(SELECT queue FROM grail_jobs.pauses))
            ORDER BY j.priority,j.id LIMIT 1 FOR UPDATE OF j SKIP LOCKED)
        RETURNING p.queue,p.id,p.attempts,p.payload,p.retry_counts;
    IF NOT FOUND AND more THEN
        RETURN QUERY SELECT ''::text,NULL::bigint,0,NULL::jsonb,NULL::jsonb;
    END IF;
END
$$;

---- create above / drop below ----

DROP FUNCTION grail_jobs.poll_selected(text[],integer[],boolean,text,interval);
DROP INDEX grail_jobs.pending_global_priority;
