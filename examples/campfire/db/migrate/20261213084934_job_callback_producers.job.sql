-- From job (15)
-- Keep an application-owned callback pair on the existing durable batch row.
-- Only the selected outcome and finish callback participate in this decision.
LOCK TABLE grail_jobs.batches IN ACCESS EXCLUSIVE MODE;
CREATE VIEW grail_jobs.producer_batches AS
SELECT id, callback_attempt FROM grail_jobs.batches
WHERE pending=0 AND finished_at IS NULL AND started_at IS NOT NULL
 AND (coalesce(on_finish ? 'RequireProducer',false)
   OR coalesce((CASE WHEN failed>0 THEN on_failure ELSE on_success END) ? 'RequireProducer',false));

ALTER FUNCTION grail_jobs.finish_batch(bigint) RENAME TO finish_batch_v14;
CREATE FUNCTION grail_jobs.finish_batch(bid bigint) RETURNS boolean LANGUAGE plpgsql AS $$
BEGIN
    -- Callers already hold the batch lock. This also guards older sweepers.
    IF EXISTS (SELECT FROM grail_jobs.producer_batches WHERE id=bid) THEN
        RETURN false;
    END IF;
    RETURN grail_jobs.finish_batch_v14(bid);
END
$$;

---- create above / drop below ----

DO $$
BEGIN
    LOCK TABLE grail_jobs.batches IN ACCESS EXCLUSIVE MODE;
    IF EXISTS (SELECT FROM grail_jobs.batches WHERE finished_at IS NULL AND
        (on_success ? 'RequireProducer' OR on_failure ? 'RequireProducer' OR on_finish ? 'RequireProducer')) THEN
        RAISE EXCEPTION 'Finish batches requiring producers before rolling back';
    END IF;
END
$$;
DROP FUNCTION grail_jobs.finish_batch(bigint);
ALTER FUNCTION grail_jobs.finish_batch_v14(bigint) RENAME TO finish_batch;
DROP VIEW grail_jobs.producer_batches;
