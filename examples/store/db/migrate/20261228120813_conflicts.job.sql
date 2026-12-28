-- From job (24)
-- Schedulers lock a task before they queue its job, so take the tables in that order.
LOCK TABLE grail_jobs.recurring_tasks IN ACCESS EXCLUSIVE MODE;

ALTER TABLE grail_jobs.recurring_tasks ADD COLUMN discard_if_waiting boolean DEFAULT false NOT NULL;
ALTER TABLE grail_jobs.pending ADD COLUMN discard_if_waiting boolean DEFAULT false NOT NULL,
    ADD COLUMN claimed_at timestamp with time zone; -- The first claim ever. attempts can go back to 0.

-- A job that has run may have done part of its work, so its key no longer drops it. Which
-- stored jobs have run can't be told, since a wait or a shutdown takes the attempt back.
UPDATE grail_jobs.pending SET claimed_at=statement_timestamp(),discard_on_conflict=false
    WHERE concurrency_key IS NOT NULL;

CREATE FUNCTION grail_jobs.mark_claimed() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    NEW.claimed_at := clock_timestamp();
    NEW.discard_on_conflict := false;
    RETURN NEW;
END
$$;
CREATE TRIGGER mark_claimed BEFORE UPDATE OF claim_token ON grail_jobs.pending FOR EACH ROW
    WHEN (new.claim_token IS NOT NULL AND old.claimed_at IS NULL) EXECUTE FUNCTION grail_jobs.mark_claimed();

CREATE OR REPLACE FUNCTION grail_jobs.admit_ready() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    k bytea;
    q text;
    extra bigint[];
    waiting bigint;
BEGIN
    -- check_inserted_limits has locked every key of this statement. Go refuses a time or
    -- a start limit for these jobs, but a hook can add one to a recurring task. Then keep the job.
    IF EXISTS (SELECT FROM inserted WHERE discard_if_waiting) THEN
        FOR k,q,extra IN SELECT concurrency_key,queue,array_agg(id ORDER BY id) FROM inserted
            WHERE discard_if_waiting AND admission_id IS NOT NULL AND start_by IS NULL
            GROUP BY concurrency_key,queue ORDER BY concurrency_key,queue
        LOOP
            -- Only a job that is sure to start after this transaction can stand for
            -- the new one. The lock keeps workers off it until then, and a job that
            -- a worker is just taking is skipped.
            SELECT id INTO waiting FROM grail_jobs.pending
                WHERE concurrency_key=k AND queue=q AND (slot IS NOT NULL OR blocked)
                  AND claim_token IS NULL AND claimed_at IS NULL AND failed_at IS NULL
                  AND start_by IS NULL AND available_at<=clock_timestamp()
                LIMIT 1 FOR UPDATE SKIP LOCKED;
            IF FOUND THEN
                -- A clear that began earlier must leave the job, which is now newer work.
                UPDATE grail_jobs.pending SET admission_id=nextval('grail_jobs.admission_ids') WHERE id=waiting;
            ELSE
                extra := extra[2:];
            END IF;
            IF cardinality(extra)>0 THEN
                DELETE FROM grail_jobs.pending WHERE id=ANY(extra);
            END IF;
        END LOOP;
    END IF;
    FOR k IN SELECT DISTINCT concurrency_key FROM inserted
        WHERE concurrency_key IS NOT NULL AND admission_id IS NOT NULL ORDER BY concurrency_key
    LOOP
        PERFORM grail_jobs.dispatch(k);
    END LOOP;
    RETURN NULL;
END
$$;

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
    INSERT INTO grail_jobs.pending(queue,payload,priority,concurrency_key,concurrency_limit,reservation_duration,discard_on_conflict,discard_if_waiting,task_id,start_by)
        VALUES(task.queue,task.payload,task.priority,task.concurrency_key,task.concurrency_limit,task.reservation_duration,task.discard_on_conflict,task.discard_if_waiting,task.id,due_at+task.start_within)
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

CREATE OR REPLACE FUNCTION grail_jobs.admit_ready() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE k bytea;
BEGIN
    FOR k IN SELECT DISTINCT concurrency_key FROM inserted
        WHERE concurrency_key IS NOT NULL AND admission_id IS NOT NULL ORDER BY concurrency_key
    LOOP
        PERFORM grail_jobs.dispatch(k);
    END LOOP;
    RETURN NULL;
END
$$;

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

DROP TRIGGER mark_claimed ON grail_jobs.pending;
DROP FUNCTION grail_jobs.mark_claimed();
ALTER TABLE grail_jobs.pending DROP COLUMN claimed_at, DROP COLUMN discard_if_waiting;
ALTER TABLE grail_jobs.recurring_tasks DROP COLUMN discard_if_waiting;
