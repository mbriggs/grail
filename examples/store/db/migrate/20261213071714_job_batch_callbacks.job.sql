-- From job (14)
-- A callback may need its own arguments, due time, priority and admission
-- settings. Never wait for an unrelated key while holding a batch lock.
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
    INSERT INTO grail_jobs.pending(queue,payload,priority,available_at,
        concurrency_key,concurrency_limit,reservation_duration,discard_on_conflict)
    VALUES(cb->>'Queue',result,(cb->>'Priority')::integer,
           coalesce((cb->>'At')::timestamptz,clock_timestamp()),
           k,(cb->>'Limit')::integer,((cb->>'Micros')||' microseconds')::interval,
           coalesce((cb->>'Discard')::boolean,false));
END
$$;

ALTER FUNCTION grail_jobs.finish_batch(bigint) RENAME TO finish_batch_v9;
CREATE FUNCTION grail_jobs.finish_batch(bid bigint) RETURNS boolean LANGUAGE plpgsql AS $$
DECLARE b grail_jobs.batches; result jsonb;
BEGIN
    UPDATE grail_jobs.batches SET finished_at=clock_timestamp(),callback_error=NULL
    WHERE id=bid AND pending=0 AND started_at IS NOT NULL AND finished_at IS NULL
    RETURNING * INTO b;
    IF NOT FOUND THEN RETURN false; END IF;
    result := jsonb_build_object('ID',b.id,'Description',b.description,'Metadata',b.metadata,
        'Total',b.total,'Completed',b.total-b.failed,'Failed',b.failed,'FinishedAt',b.finished_at);
    PERFORM grail_jobs.enqueue_batch_callback(CASE WHEN b.failed>0 THEN b.on_failure ELSE b.on_success END,result);
    PERFORM grail_jobs.enqueue_batch_callback(b.on_finish,result);
    RETURN true;
EXCEPTION
    WHEN serialization_failure THEN RAISE;
    WHEN OTHERS THEN
        UPDATE grail_jobs.batches SET callback_error=SQLSTATE,callback_attempt=clock_timestamp() WHERE id=bid;
        RETURN false;
END
$$;

---- create above / drop below ----

DO $$
BEGIN
    LOCK TABLE grail_jobs.batches IN ACCESS EXCLUSIVE MODE;
    IF EXISTS (SELECT FROM grail_jobs.batches b,
        LATERAL unnest(ARRAY[b.on_success,b.on_failure,b.on_finish]) cb
        WHERE b.finished_at IS NULL AND cb ?| ARRAY['Arguments','KeyDigest']) THEN
        RAISE EXCEPTION 'Finish batches with custom callbacks before rolling back';
    END IF;
END
$$;
DROP FUNCTION grail_jobs.finish_batch(bigint);
ALTER FUNCTION grail_jobs.finish_batch_v9(bigint) RENAME TO finish_batch;
DROP FUNCTION grail_jobs.enqueue_batch_callback(jsonb,jsonb);
