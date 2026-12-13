-- From job (12)
-- The scheduler calculates the next calendar instant in Go. Compare with
-- the selected task under lock before using its current payload and limits.
CREATE FUNCTION grail_jobs.enqueue_recurring(
    task_id bigint, due_at timestamptz, expected_schedule text, expected_queue text, following_at timestamptz
) RETURNS bigint LANGUAGE plpgsql AS $$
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

---- create above / drop below ----

DROP FUNCTION grail_jobs.enqueue_recurring(bigint,timestamptz,text,text,timestamptz);
