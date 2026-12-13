CREATE SCHEMA grail_jobs;
CREATE TABLE grail_jobs.pending (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    queue text NOT NULL,
    payload jsonb NOT NULL,
    attempts integer NOT NULL DEFAULT 0,
    available_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX pending_ready ON grail_jobs.pending(queue, available_at, id);
CREATE TABLE grail_jobs.deliveries (
    job_id bigint PRIMARY KEY,
    recipient text NOT NULL,
    subject text NOT NULL,
    body text NOT NULL,
    delivered_at timestamptz NOT NULL DEFAULT now()
);

---- create above / drop below ----

DROP TABLE grail_jobs.deliveries, grail_jobs.pending;
DROP SCHEMA grail_jobs;
