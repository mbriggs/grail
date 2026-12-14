-- From job (25)
-- Build before dropping the old index to keep the stronger lock short.
CREATE INDEX batches_callback_order ON grail_jobs.batches (coalesce(callback_attempt,started_at),id)
    WHERE finished_at IS NULL AND pending=0 AND started_at IS NOT NULL;
DROP INDEX grail_jobs.batches_stalled;

---- create above / drop below ----

CREATE INDEX batches_stalled ON grail_jobs.batches(callback_attempt,id) WHERE finished_at IS NULL AND pending=0;
DROP INDEX grail_jobs.batches_callback_order;
