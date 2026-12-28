-- From job (22)
-- Schedulers lock a task before they queue its job, so take the tables in that order.
LOCK TABLE grail_jobs.recurring_tasks IN ACCESS EXCLUSIVE MODE;

-- A worker drops a job that it takes after start_by, unless some of its steps are done.
ALTER TABLE grail_jobs.recurring_tasks ADD COLUMN start_within interval;
ALTER TABLE grail_jobs.pending ADD COLUMN start_by timestamp with time zone;

-- Many jobs can be late after an outage, and each looks for its own unclear call.
CREATE INDEX effects_job ON grail_jobs.effects(job_id) WHERE finished_at IS NULL;

CREATE OR REPLACE FUNCTION grail_jobs.enqueue_recurring(task_id bigint, due_at timestamp with time zone, expected_schedule text, expected_queue text, following_at timestamp with time zone) RETURNS bigint
    LANGUAGE plpgsql
    AS $$
DECLARE
    task grail_jobs.recurring_tasks%ROWTYPE;
    inserted_id bigint;
BEGIN
    IF following_at IS NULL OR following_at <= due_at THEN
        RAISE EXCEPTION 'Expected a later occurrence';
    END IF;
    SELECT * INTO task FROM grail_jobs.recurring_tasks
        WHERE id=task_id AND next_at=due_at AND schedule=expected_schedule AND queue=expected_queue
        FOR UPDATE SKIP LOCKED;
    IF NOT FOUND THEN RETURN 0; END IF;
    UPDATE grail_jobs.recurring_tasks SET next_at=following_at WHERE id=task_id;
    IF EXISTS (SELECT FROM grail_jobs.recurring_executions e
               WHERE e.task_key=task.task_key AND e.run_at=due_at) THEN
        RETURN 0;
    END IF;
    INSERT INTO grail_jobs.pending(queue,payload,priority,concurrency_key,concurrency_limit,reservation_duration,discard_on_conflict,task_id,start_by)
        VALUES(task.queue,task.payload,task.priority,task.concurrency_key,task.concurrency_limit,task.reservation_duration,task.discard_on_conflict,task.id,due_at+task.start_within)
        RETURNING id INTO inserted_id;
    -- The admission trigger can discard an occurrence on conflict.
    IF NOT EXISTS (SELECT FROM grail_jobs.pending WHERE id=inserted_id) THEN RETURN 0; END IF;
    INSERT INTO grail_jobs.recurring_executions(task_key,run_at,job_id)
        VALUES(task.task_key,due_at,inserted_id);
    RETURN inserted_id;
END
$$;

---- create above / drop below ----

LOCK TABLE grail_jobs.recurring_tasks IN ACCESS EXCLUSIVE MODE;

DROP INDEX grail_jobs.effects_job;

CREATE OR REPLACE FUNCTION grail_jobs.enqueue_recurring(task_id bigint, due_at timestamp with time zone, expected_schedule text, expected_queue text, following_at timestamp with time zone) RETURNS bigint
    LANGUAGE plpgsql
    AS $$
DECLARE
    task grail_jobs.recurring_tasks%ROWTYPE;
    inserted_id bigint;
BEGIN
    IF following_at IS NULL OR following_at <= due_at THEN
        RAISE EXCEPTION 'Expected a later occurrence';
    END IF;
    SELECT * INTO task FROM grail_jobs.recurring_tasks
        WHERE id=task_id AND next_at=due_at AND schedule=expected_schedule AND queue=expected_queue
        FOR UPDATE SKIP LOCKED;
    IF NOT FOUND THEN RETURN 0; END IF;
    UPDATE grail_jobs.recurring_tasks SET next_at=following_at WHERE id=task_id;
    IF EXISTS (SELECT FROM grail_jobs.recurring_executions e
               WHERE e.task_key=task.task_key AND e.run_at=due_at) THEN
        RETURN 0;
    END IF;
    INSERT INTO grail_jobs.pending(queue,payload,priority,concurrency_key,concurrency_limit,reservation_duration,discard_on_conflict,task_id)
        VALUES(task.queue,task.payload,task.priority,task.concurrency_key,task.concurrency_limit,task.reservation_duration,task.discard_on_conflict,task.id)
        RETURNING id INTO inserted_id;
    -- The admission trigger can discard an occurrence on conflict.
    IF NOT EXISTS (SELECT FROM grail_jobs.pending WHERE id=inserted_id) THEN RETURN 0; END IF;
    INSERT INTO grail_jobs.recurring_executions(task_key,run_at,job_id)
        VALUES(task.task_key,due_at,inserted_id);
    RETURN inserted_id;
END
$$;

ALTER TABLE grail_jobs.pending DROP COLUMN start_by;
ALTER TABLE grail_jobs.recurring_tasks DROP COLUMN start_within;
