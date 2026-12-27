-- From job (19)
-- Schedulers lock a task before they queue its job, so take the tables in that order.
LOCK TABLE grail_jobs.recurring_tasks IN SHARE ROW EXCLUSIVE MODE;

-- A job remembers the recurring task that queued it. Jobs queued before this don't.
-- A task that is removed and comes back has another ID, so it starts over.
ALTER TABLE grail_jobs.pending ADD COLUMN task_id bigint;
CREATE INDEX pending_task ON grail_jobs.pending(task_id) WHERE task_id IS NOT NULL;

-- Finishing jobs only insert here, and skip rows that another one is removing. A
-- column on recurring_tasks would make them wait for the scheduler, which locks the
-- task before the concurrency key. They already hold the key.
CREATE TABLE grail_jobs.task_successes (
    task_id bigint NOT NULL,
    succeeded_at timestamp with time zone NOT NULL,
    job_id bigint NOT NULL,
    PRIMARY KEY (task_id, succeeded_at, job_id)
);

-- A job can finish while its task is being removed. The row it leaves belongs to no
-- task, and goes with the next one that is removed. Never wait for such a job here.
CREATE FUNCTION grail_jobs.forget_successes() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    DELETE FROM grail_jobs.task_successes WHERE (task_id,succeeded_at,job_id) IN (
        SELECT task_id,succeeded_at,job_id FROM grail_jobs.task_successes s
        WHERE NOT EXISTS (SELECT FROM grail_jobs.recurring_tasks t WHERE t.id=s.task_id)
        FOR UPDATE SKIP LOCKED);
    RETURN NULL;
END
$$;
CREATE TRIGGER forget_successes AFTER DELETE ON grail_jobs.recurring_tasks FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.forget_successes();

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

---- create above / drop below ----

LOCK TABLE grail_jobs.recurring_tasks IN ACCESS EXCLUSIVE MODE;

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
    INSERT INTO grail_jobs.pending(queue,payload,priority,concurrency_key,concurrency_limit,reservation_duration,discard_on_conflict)
        VALUES(task.queue,task.payload,task.priority,task.concurrency_key,task.concurrency_limit,task.reservation_duration,task.discard_on_conflict)
        RETURNING id INTO inserted_id;
    -- The admission trigger can discard an occurrence on conflict.
    IF NOT EXISTS (SELECT FROM grail_jobs.pending WHERE id=inserted_id) THEN RETURN 0; END IF;
    INSERT INTO grail_jobs.recurring_executions(task_key,run_at,job_id)
        VALUES(task.task_key,due_at,inserted_id);
    RETURN inserted_id;
END
$$;
DROP TRIGGER forget_successes ON grail_jobs.recurring_tasks;
DROP FUNCTION grail_jobs.forget_successes();
DROP TABLE grail_jobs.task_successes;
ALTER TABLE grail_jobs.pending DROP COLUMN task_id;
