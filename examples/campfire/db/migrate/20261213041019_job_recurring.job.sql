-- From job (8)
CREATE TABLE grail_jobs.recurring_tasks (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    task_key text NOT NULL UNIQUE,
    dynamic boolean NOT NULL,
    schedule text NOT NULL,
    next_at timestamptz NOT NULL,
    queue text NOT NULL,
    payload jsonb NOT NULL,
    priority integer NOT NULL,
    concurrency_key bytea,
    concurrency_limit integer,
    reservation_duration interval,
    discard_on_conflict boolean NOT NULL
);
CREATE INDEX recurring_due ON grail_jobs.recurring_tasks(next_at,id);

-- Keep deduplication independent of a task's configuration and job lifetime.
CREATE TABLE grail_jobs.recurring_executions (
    task_key text NOT NULL,
    run_at timestamptz NOT NULL,
    job_id bigint NOT NULL,
    PRIMARY KEY (task_key,run_at)
);
CREATE INDEX recurring_age ON grail_jobs.recurring_executions(run_at);

---- create above / drop below ----

DO $$
BEGIN
    IF EXISTS (SELECT FROM grail_jobs.recurring_tasks WHERE dynamic) THEN
        RAISE EXCEPTION 'unschedule dynamic tasks before removing recurring jobs';
    END IF;
END
$$;
DROP TABLE grail_jobs.recurring_executions, grail_jobs.recurring_tasks;
