-- From job (16)
LOCK TABLE grail_jobs.batches IN ACCESS EXCLUSIVE MODE;
ALTER TABLE grail_jobs.pending ADD COLUMN environment jsonb;
ALTER FUNCTION grail_jobs.enqueue_batch_callback(jsonb,jsonb) RENAME TO enqueue_batch_callback_v14;
CREATE FUNCTION grail_jobs.enqueue_batch_callback(cb jsonb,result jsonb) RETURNS void LANGUAGE plpgsql AS $$
DECLARE k bytea;
BEGIN
    IF cb IS NULL THEN RETURN; END IF;
    IF cb ? 'Arguments' THEN
        result := result || jsonb_build_object('Arguments',cb->'Arguments');
    END IF;
    IF cb ? 'KeyDigest' THEN
        k := decode(cb->>'KeyDigest','hex');
        IF NOT pg_try_advisory_xact_lock(hashtextextended(encode(k,'hex'),1729)) THEN
            RAISE EXCEPTION 'Callback admission busy' USING ERRCODE='55P03';
        END IF;
    END IF;
    INSERT INTO grail_jobs.pending(queue,payload,environment,priority,available_at,
        concurrency_key,concurrency_limit,reservation_duration,discard_on_conflict)
    VALUES(cb->>'Queue',result,cb->'Environment',(cb->>'Priority')::integer,
           coalesce((cb->>'At')::timestamptz,clock_timestamp()),
           k,(cb->>'Limit')::integer,((cb->>'Micros')||' microseconds')::interval,
           coalesce((cb->>'Discard')::boolean,false));
END
$$;

---- create above / drop below ----

LOCK TABLE grail_jobs.batches, grail_jobs.pending IN ACCESS EXCLUSIVE MODE;
DO $$
BEGIN
    IF EXISTS (SELECT FROM grail_jobs.pending WHERE environment IS NOT NULL)
        OR EXISTS (SELECT FROM grail_jobs.batches WHERE finished_at IS NULL AND
            (on_success ? 'Environment' OR on_failure ? 'Environment' OR on_finish ? 'Environment')) THEN
        RAISE EXCEPTION 'Drain jobs and batches with execution environments before rolling back';
    END IF;
END
$$;
DROP FUNCTION grail_jobs.enqueue_batch_callback(jsonb,jsonb);
ALTER FUNCTION grail_jobs.enqueue_batch_callback_v14(jsonb,jsonb) RENAME TO enqueue_batch_callback;
ALTER TABLE grail_jobs.pending DROP COLUMN environment;
