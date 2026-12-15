-- From job (1)
CREATE SCHEMA grail_jobs;

CREATE TABLE grail_jobs.pending (
    id bigint GENERATED ALWAYS AS IDENTITY,
    queue text NOT NULL,
    payload jsonb NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    available_at timestamp with time zone DEFAULT statement_timestamp() NOT NULL,
    claim_token text,
    failed_at timestamp with time zone,
    last_error text,
    priority integer DEFAULT 0 NOT NULL,
    failure_id bigint,
    retry_counts jsonb DEFAULT '{}'::jsonb NOT NULL,
    concurrency_key bytea,
    concurrency_limit integer,
    reservation_duration interval,
    discard_on_conflict boolean DEFAULT false NOT NULL,
    slot integer,
    reserved_until timestamp with time zone,
    blocked boolean DEFAULT false NOT NULL,
    admission_id bigint,
    batch_id bigint,
    environment jsonb,
    enqueued_at timestamp with time zone,
    scheduled_at timestamp with time zone,
    continuation jsonb DEFAULT '{}'::jsonb NOT NULL,
    CONSTRAINT blocked_waiting CHECK (((NOT blocked) OR ((claim_token IS NULL) AND (failed_at IS NULL)))),
    CONSTRAINT concurrency_ownership CHECK ((((slot IS NULL) AND (reserved_until IS NULL)) OR ((slot IS NOT NULL) AND ((slot >= 1) AND (slot <= concurrency_limit)) AND (reserved_until IS NOT NULL) AND (NOT blocked) AND (failed_at IS NULL)))),
    CONSTRAINT concurrency_settings CHECK ((((concurrency_key IS NULL) AND (concurrency_limit IS NULL) AND (reservation_duration IS NULL) AND (NOT discard_on_conflict) AND (NOT blocked) AND (slot IS NULL)) OR ((concurrency_key IS NOT NULL) AND (octet_length(concurrency_key) = 32) AND (concurrency_limit IS NOT NULL) AND ((concurrency_limit >= 1) AND (concurrency_limit <= 2147483646)) AND (reservation_duration IS NOT NULL) AND (reservation_duration > '00:00:00'::interval) AND ((claim_token IS NULL) OR (slot IS NOT NULL))))),
    CONSTRAINT failed_unclaimed CHECK (((failed_at IS NULL) OR (claim_token IS NULL))),
    CONSTRAINT failure_identity CHECK (((failed_at IS NULL) = (failure_id IS NULL))),
    CONSTRAINT pending_continuation_check CHECK ((jsonb_typeof(continuation) = 'object'::text)),
    CONSTRAINT pending_retry_counts_check CHECK ((jsonb_typeof(retry_counts) = 'object'::text))
);
CREATE SEQUENCE grail_jobs.admission_ids;
ALTER SEQUENCE grail_jobs.admission_ids OWNED BY grail_jobs.pending.admission_id;

CREATE TABLE grail_jobs.batch_counts (
    batch_id bigint NOT NULL,
    bucket smallint NOT NULL,
    remaining bigint NOT NULL,
    resolved bigint DEFAULT 0 NOT NULL,
    failures bigint DEFAULT 0 NOT NULL,
    CONSTRAINT batch_counts_check CHECK (((failures >= 0) AND (failures <= resolved))),
    CONSTRAINT batch_counts_remaining_check CHECK ((remaining >= 0)),
    CONSTRAINT batch_counts_resolved_check CHECK ((resolved >= 0))
);

CREATE TABLE grail_jobs.batches (
    id bigint GENERATED ALWAYS AS IDENTITY,
    description text NOT NULL,
    metadata jsonb NOT NULL,
    on_success jsonb,
    on_failure jsonb,
    on_finish jsonb,
    total bigint DEFAULT 0 NOT NULL,
    pending bigint DEFAULT 0 NOT NULL,
    failed bigint DEFAULT 0 NOT NULL,
    started_at timestamp with time zone,
    finished_at timestamp with time zone,
    callback_error text,
    callback_attempt timestamp with time zone,
    CONSTRAINT batches_check CHECK (((pending >= 0) AND (failed >= 0) AND ((pending + failed) <= total))),
    CONSTRAINT batches_check1 CHECK (((finished_at IS NULL) OR ((started_at IS NOT NULL) AND (pending = 0))))
);
CREATE VIEW grail_jobs.batch_status AS
 SELECT b.id,
    b.description,
    b.metadata,
    b.total,
    (b.pending - c.resolved) AS pending,
    (b.failed + c.failures) AS failed,
    b.started_at,
    b.finished_at,
    b.callback_error
   FROM (grail_jobs.batches b
     CROSS JOIN LATERAL ( SELECT (COALESCE(sum(batch_counts.resolved), (0)::numeric))::bigint AS resolved,
            (COALESCE(sum(batch_counts.failures), (0)::numeric))::bigint AS failures
           FROM grail_jobs.batch_counts
          WHERE (batch_counts.batch_id = b.id)) c);

CREATE TABLE grail_jobs.deliveries (
    job_id bigint NOT NULL,
    recipient text NOT NULL,
    subject text NOT NULL,
    body text NOT NULL,
    delivered_at timestamp with time zone DEFAULT now() NOT NULL
);
CREATE SEQUENCE grail_jobs.failure_ids;
ALTER SEQUENCE grail_jobs.failure_ids OWNED BY grail_jobs.pending.failure_id;

CREATE TABLE grail_jobs.key_limits (
    digest bytea NOT NULL,
    capacity integer NOT NULL
);

CREATE TABLE grail_jobs.pauses (
    queue text NOT NULL,
    created_at timestamp with time zone DEFAULT statement_timestamp() NOT NULL
);

CREATE TABLE grail_jobs.processes (
    id bigint GENERATED ALWAYS AS IDENTITY,
    supervisor text NOT NULL,
    name text NOT NULL,
    kind text NOT NULL,
    hostname text NOT NULL,
    pid integer NOT NULL,
    concurrency integer NOT NULL,
    active integer DEFAULT 0 NOT NULL,
    started_at timestamp with time zone DEFAULT statement_timestamp() NOT NULL,
    heartbeat_at timestamp with time zone DEFAULT statement_timestamp() NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    dispatcher jsonb
);
CREATE VIEW grail_jobs.producer_batches AS
 SELECT id,
    callback_attempt
   FROM grail_jobs.batches
  WHERE ((pending = 0) AND (finished_at IS NULL) AND (started_at IS NOT NULL) AND (COALESCE((on_finish ? 'RequireProducer'::text), false) OR COALESCE((
        CASE
            WHEN (failed > 0) THEN on_failure
            ELSE on_success
        END ? 'RequireProducer'::text), false)));

CREATE TABLE grail_jobs.recurring_executions (
    task_key text NOT NULL,
    run_at timestamp with time zone NOT NULL,
    job_id bigint NOT NULL
);

CREATE TABLE grail_jobs.recurring_tasks (
    id bigint GENERATED ALWAYS AS IDENTITY,
    task_key text NOT NULL,
    dynamic boolean NOT NULL,
    schedule text NOT NULL,
    next_at timestamp with time zone NOT NULL,
    queue text NOT NULL,
    payload jsonb NOT NULL,
    priority integer NOT NULL,
    concurrency_key bytea,
    concurrency_limit integer,
    reservation_duration interval,
    discard_on_conflict boolean NOT NULL
);

ALTER TABLE ONLY grail_jobs.batch_counts
    ADD CONSTRAINT batch_counts_pkey PRIMARY KEY (batch_id, bucket);
ALTER TABLE ONLY grail_jobs.batches
    ADD CONSTRAINT batches_pkey PRIMARY KEY (id);
ALTER TABLE ONLY grail_jobs.deliveries
    ADD CONSTRAINT deliveries_pkey PRIMARY KEY (job_id);
ALTER TABLE ONLY grail_jobs.key_limits
    ADD CONSTRAINT key_limits_pkey PRIMARY KEY (digest);
ALTER TABLE ONLY grail_jobs.pauses
    ADD CONSTRAINT pauses_pkey PRIMARY KEY (queue);
ALTER TABLE ONLY grail_jobs.pending
    ADD CONSTRAINT pending_pkey PRIMARY KEY (id);
ALTER TABLE ONLY grail_jobs.processes
    ADD CONSTRAINT processes_pkey PRIMARY KEY (id);
ALTER TABLE ONLY grail_jobs.recurring_executions
    ADD CONSTRAINT recurring_executions_pkey PRIMARY KEY (task_key, run_at);
ALTER TABLE ONLY grail_jobs.recurring_tasks
    ADD CONSTRAINT recurring_tasks_pkey PRIMARY KEY (id);
ALTER TABLE ONLY grail_jobs.recurring_tasks
    ADD CONSTRAINT recurring_tasks_task_key_key UNIQUE (task_key);

CREATE INDEX batches_callback_order ON grail_jobs.batches USING btree (COALESCE(callback_attempt, started_at), id) WHERE ((finished_at IS NULL) AND (pending = 0) AND (started_at IS NOT NULL));
CREATE INDEX batches_clearable ON grail_jobs.batches USING btree (finished_at) WHERE ((failed = 0) AND (finished_at IS NOT NULL));
CREATE INDEX pending_admission ON grail_jobs.pending USING btree (concurrency_key, available_at) WHERE ((concurrency_key IS NOT NULL) AND (slot IS NULL) AND (NOT blocked) AND (failed_at IS NULL) AND (admission_id IS NOT NULL));
CREATE INDEX pending_batch ON grail_jobs.pending USING btree (batch_id) WHERE (batch_id IS NOT NULL);
CREATE INDEX pending_blocked ON grail_jobs.pending USING btree (queue, concurrency_key) WHERE blocked;
CREATE INDEX pending_capacity ON grail_jobs.pending USING btree (concurrency_key, concurrency_limit) WHERE (concurrency_key IS NOT NULL);
CREATE INDEX pending_clear ON grail_jobs.pending USING btree (queue, admission_id) WHERE ((failed_at IS NULL) AND (claim_token IS NULL) AND ((concurrency_key IS NULL) OR (slot IS NOT NULL)));
CREATE INDEX pending_dispatch ON grail_jobs.pending USING btree (queue, available_at, priority, id) WHERE ((concurrency_key IS NOT NULL) AND (admission_id IS NULL) AND (failed_at IS NULL));
CREATE INDEX pending_expiry ON grail_jobs.pending USING btree ((
CASE
    WHEN (claim_token IS NULL) THEN reserved_until
    ELSE available_at
END), concurrency_key) WHERE (slot IS NOT NULL);
CREATE INDEX pending_failed ON grail_jobs.pending USING btree (queue, failed_at, id) WHERE (failed_at IS NOT NULL);
CREATE UNIQUE INDEX pending_failure_id ON grail_jobs.pending USING btree (queue, failure_id) WHERE (failure_id IS NOT NULL);
CREATE INDEX pending_global_dispatch ON grail_jobs.pending USING btree (available_at, priority, id) WHERE ((concurrency_key IS NOT NULL) AND (admission_id IS NULL) AND (failed_at IS NULL));
CREATE INDEX pending_global_priority ON grail_jobs.pending USING btree (priority, id) WHERE ((failed_at IS NULL) AND ((concurrency_key IS NULL) OR (slot IS NOT NULL)));
CREATE INDEX pending_priority ON grail_jobs.pending USING btree (queue, priority, id) WHERE ((failed_at IS NULL) AND ((concurrency_key IS NULL) OR (slot IS NOT NULL)));
CREATE INDEX pending_ready ON grail_jobs.pending USING btree (queue, available_at, id) WHERE (failed_at IS NULL);
CREATE UNIQUE INDEX pending_slot ON grail_jobs.pending USING btree (concurrency_key, slot) WHERE (slot IS NOT NULL);
CREATE INDEX pending_waiting ON grail_jobs.pending USING btree (concurrency_key, priority, id) WHERE ((concurrency_key IS NOT NULL) AND (slot IS NULL) AND (failed_at IS NULL) AND (admission_id IS NOT NULL));
CREATE INDEX processes_expiry ON grail_jobs.processes USING btree (expires_at, id);
CREATE INDEX recurring_age ON grail_jobs.recurring_executions USING btree (run_at);
CREATE INDEX recurring_due ON grail_jobs.recurring_tasks USING btree (next_at, id);
ALTER TABLE ONLY grail_jobs.batch_counts
    ADD CONSTRAINT batch_counts_batch_id_fkey FOREIGN KEY (batch_id) REFERENCES grail_jobs.batches(id);
ALTER TABLE ONLY grail_jobs.pending
    ADD CONSTRAINT pending_batch_id_fkey FOREIGN KEY (batch_id) REFERENCES grail_jobs.batches(id);

-- Queue operations and trigger functions.
CREATE FUNCTION grail_jobs.add_batch_jobs() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE g record; k bytea;
BEGIN
    -- Dispatch and release take key locks before they can resolve a batch.
    -- Follow that order here too, including mixed COPY input.
    IF NOT EXISTS (SELECT FROM inserted WHERE batch_id IS NOT NULL) THEN RETURN NULL; END IF;
    FOR k IN SELECT DISTINCT concurrency_key FROM inserted WHERE concurrency_key IS NOT NULL ORDER BY concurrency_key LOOP
        PERFORM pg_advisory_xact_lock(hashtextextended(encode(k,'hex'),1729));
    END LOOP;
    FOR g IN SELECT batch_id,count(*) AS n FROM inserted WHERE batch_id IS NOT NULL
             GROUP BY batch_id ORDER BY batch_id
    LOOP
        UPDATE grail_jobs.batches SET total=total+g.n,pending=pending+g.n
        WHERE id=g.batch_id AND finished_at IS NULL;
        IF NOT FOUND THEN RAISE EXCEPTION 'batch % already finished',g.batch_id USING ERRCODE='GB001'; END IF;
    END LOOP;
    RETURN NULL;
END
$$;

CREATE FUNCTION grail_jobs.admit_inserted() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE k bytea;
BEGIN
    FOR k IN SELECT DISTINCT concurrency_key FROM inserted WHERE concurrency_key IS NOT NULL
        ORDER BY concurrency_key
    LOOP
        PERFORM grail_jobs.dispatch(k);
    END LOOP;
    RETURN NULL;
END
$$;

CREATE FUNCTION grail_jobs.admit_ready() RETURNS trigger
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

CREATE FUNCTION grail_jobs.batch_failure() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF OLD.failed_at IS NULL AND NEW.failed_at IS NOT NULL THEN
        IF OLD.concurrency_key IS NOT NULL THEN
            PERFORM pg_advisory_xact_lock(hashtextextended(encode(OLD.concurrency_key,'hex'),1729));
        END IF;
        PERFORM grail_jobs.resolve_batch(OLD.batch_id,1,1);
    ELSIF OLD.failed_at IS NOT NULL AND NEW.failed_at IS NULL THEN
        NEW.batch_id := NULL;
    END IF;
    RETURN NEW;
END
$$;

CREATE FUNCTION grail_jobs.check_inserted_limits() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NOT EXISTS (SELECT FROM inserted WHERE concurrency_key IS NOT NULL) THEN RETURN NULL; END IF;
    INSERT INTO grail_jobs.key_limits(digest,capacity)
        SELECT concurrency_key,min(concurrency_limit) FROM inserted
        WHERE concurrency_key IS NOT NULL GROUP BY concurrency_key ORDER BY concurrency_key
        ON CONFLICT(digest) DO UPDATE SET capacity=excluded.capacity WHERE false;
    IF EXISTS (SELECT FROM inserted i JOIN grail_jobs.key_limits l ON l.digest=i.concurrency_key
               WHERE i.concurrency_limit<>l.capacity) THEN
        RAISE EXCEPTION 'Inconsistent concurrency limits for a shared job key';
    END IF;
    RETURN NULL;
END
$$;

CREATE FUNCTION grail_jobs.claim(q text, token text, lease interval) RETURNS TABLE(job_id bigint, attempt integer, body jsonb, counts jsonb)
    LANGUAGE plpgsql
    AS $$
DECLARE instant timestamptz;
BEGIN
    PERFORM grail_jobs.dispatch_due(q);
    instant := clock_timestamp();
    RETURN QUERY UPDATE grail_jobs.pending p SET claim_token=token,attempts=p.attempts+1,available_at=instant+lease
        WHERE p.id=(SELECT j.id FROM grail_jobs.pending j
            WHERE j.queue=q AND j.failed_at IS NULL AND j.available_at<=instant
              AND (j.concurrency_key IS NULL OR j.slot IS NOT NULL)
              AND NOT EXISTS (SELECT FROM grail_jobs.pauses WHERE queue=q)
            ORDER BY j.priority,j.id LIMIT 1 FOR UPDATE SKIP LOCKED)
        RETURNING p.id,p.attempts,p.payload,p.retry_counts;
END
$$;

CREATE FUNCTION grail_jobs.count_batch_delete() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE g record; left_in_bucket bigint; drained bigint[] := '{}';
BEGIN
    FOR g IN SELECT batch_id,id%16 AS bucket,count(*) AS n FROM deleted
             WHERE batch_id IS NOT NULL AND failed_at IS NULL
             GROUP BY batch_id,id%16 ORDER BY batch_id,id%16
    LOOP
        UPDATE grail_jobs.batch_counts c SET remaining=remaining-g.n,resolved=resolved+g.n
            WHERE c.batch_id=g.batch_id AND c.bucket=g.bucket RETURNING remaining INTO STRICT left_in_bucket;
        IF left_in_bucket=0 AND drained[array_length(drained,1)] IS DISTINCT FROM g.batch_id THEN
            drained := array_append(drained,g.batch_id);
        END IF;
    END LOOP;
    FOR g IN SELECT unnest(drained) AS bid LOOP
        PERFORM grail_jobs.fold_batch(g.bid);
    END LOOP;
    RETURN NULL;
END
$$;

CREATE FUNCTION grail_jobs.count_batch_failure() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE left_in_bucket bigint;
BEGIN
    IF OLD.failed_at IS NULL AND NEW.failed_at IS NOT NULL THEN
        IF OLD.concurrency_key IS NOT NULL THEN
            PERFORM FROM grail_jobs.key_limits WHERE digest=OLD.concurrency_key FOR UPDATE;
        END IF;
        UPDATE grail_jobs.batch_counts SET remaining=remaining-1,resolved=resolved+1,failures=failures+1
        WHERE batch_id=OLD.batch_id AND bucket=OLD.id%16 RETURNING remaining INTO STRICT left_in_bucket;
        IF left_in_bucket=0 THEN PERFORM grail_jobs.fold_batch(OLD.batch_id); END IF;
    ELSIF OLD.failed_at IS NOT NULL AND NEW.failed_at IS NULL THEN
        NEW.batch_id := NULL;
    END IF;
    RETURN NEW;
END
$$;

CREATE FUNCTION grail_jobs.count_batch_insert() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE k bytea; g record;
BEGIN
    IF NOT EXISTS (SELECT FROM inserted WHERE batch_id IS NOT NULL) THEN RETURN NULL; END IF;
    FOR k IN SELECT DISTINCT concurrency_key FROM inserted WHERE concurrency_key IS NOT NULL ORDER BY concurrency_key LOOP
        PERFORM pg_advisory_xact_lock(hashtextextended(encode(k,'hex'),1729));
    END LOOP;
    PERFORM FROM grail_jobs.batch_counts c WHERE c.batch_id IN (SELECT batch_id FROM inserted)
        ORDER BY c.batch_id,c.bucket FOR UPDATE;
    INSERT INTO grail_jobs.batch_counts AS c(batch_id,bucket,remaining)
    SELECT batch_id,id%16,count(*) FROM inserted WHERE batch_id IS NOT NULL
        GROUP BY batch_id,id%16 ORDER BY batch_id,id%16
    ON CONFLICT(batch_id,bucket) DO UPDATE SET remaining=c.remaining+excluded.remaining;
    FOR g IN SELECT batch_id,count(*) AS n FROM inserted WHERE batch_id IS NOT NULL
             GROUP BY batch_id ORDER BY batch_id
    LOOP
        UPDATE grail_jobs.batches SET total=total+g.n,pending=pending+g.n
        WHERE id=g.batch_id AND finished_at IS NULL;
        IF NOT FOUND THEN RAISE EXCEPTION 'batch % already finished',g.batch_id USING ERRCODE='GB001'; END IF;
    END LOOP;
    RETURN NULL;
END
$$;

CREATE FUNCTION grail_jobs.count_inserted() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE g record;
BEGIN
    IF NOT EXISTS (SELECT FROM inserted WHERE batch_id IS NOT NULL) THEN RETURN NULL; END IF;
    PERFORM FROM grail_jobs.batch_counts c WHERE c.batch_id IN (SELECT batch_id FROM inserted)
        ORDER BY c.batch_id,c.bucket FOR UPDATE;
    INSERT INTO grail_jobs.batch_counts AS c(batch_id,bucket,remaining)
    SELECT batch_id,id%16,count(*) FROM inserted WHERE batch_id IS NOT NULL
        GROUP BY batch_id,id%16 ORDER BY batch_id,id%16
    ON CONFLICT(batch_id,bucket) DO UPDATE SET remaining=c.remaining+excluded.remaining;
    FOR g IN SELECT batch_id,count(*) AS n FROM inserted WHERE batch_id IS NOT NULL
             GROUP BY batch_id ORDER BY batch_id
    LOOP
        UPDATE grail_jobs.batches SET total=total+g.n,pending=pending+g.n
        WHERE id=g.batch_id AND finished_at IS NULL;
        IF NOT FOUND THEN RAISE EXCEPTION 'batch % already finished',g.batch_id USING ERRCODE='GB001'; END IF;
    END LOOP;
    RETURN NULL;
END
$$;

CREATE FUNCTION grail_jobs.dispatch(k bytea) RETURNS void
    LANGUAGE plpgsql
    AS $$
BEGIN
    PERFORM grail_jobs.dispatch_key(k,false);
END
$$;

CREATE FUNCTION grail_jobs.dispatch_batch(q text, batch_size integer) RETURNS integer
    LANGUAGE plpgsql
    AS $_$
DECLARE
    batch record;
    processed integer := 0;
    promotion record;
BEGIN
    IF batch_size IS NULL OR batch_size < 1 THEN
        RAISE EXCEPTION 'Expected a positive batch size';
    END IF;
    FOR batch IN
        SELECT concurrency_key, array_agg(id) AS ids
        FROM grail_jobs.dispatch_page(q,batch_size)
        GROUP BY concurrency_key ORDER BY concurrency_key
    LOOP
        UPDATE grail_jobs.pending SET admission_id=nextval('grail_jobs.admission_ids')
            WHERE id=ANY(batch.ids);
        processed := processed + cardinality(batch.ids);
        PERFORM grail_jobs.dispatch(batch.concurrency_key);
    END LOOP;
    -- Select keys without taking locks. try_release rechecks the lease
    -- and locks the key and both jobs before spending a place on the page.
    FOR promotion IN
        WITH expired AS MATERIALIZED (
            SELECT DISTINCT p.concurrency_key FROM grail_jobs.pending p
            WHERE p.slot IS NOT NULL AND
              (CASE WHEN p.claim_token IS NULL THEN p.reserved_until ELSE p.available_at END)<=statement_timestamp()
              AND CASE WHEN $1 IS NULL THEN
                EXISTS (SELECT FROM grail_jobs.pending w WHERE w.blocked AND w.concurrency_key=p.concurrency_key)
              ELSE
                EXISTS (SELECT FROM grail_jobs.pending w WHERE w.blocked AND w.queue=$1 AND w.concurrency_key=p.concurrency_key)
              END
            ORDER BY p.concurrency_key
        )
        SELECT e.concurrency_key,r.* FROM expired e
        CROSS JOIN LATERAL grail_jobs.try_release(e.concurrency_key) r LIMIT $2
    LOOP
        IF current_setting('grail_jobs.capture_promotions',true)='on' THEN
            PERFORM grail_jobs.record_promotion(promotion.concurrency_key,promotion.jid,promotion.queue_name);
        END IF;
    END LOOP;
    RETURN processed;
END
$_$;

CREATE FUNCTION grail_jobs.dispatch_due(q text) RETURNS void
    LANGUAGE plpgsql
    AS $$
BEGIN
    PERFORM grail_jobs.dispatch_batch(q,500);
END
$$;

CREATE FUNCTION grail_jobs.dispatch_key(k bytea, one_waiter boolean) RETURNS TABLE(candidate_id bigint, candidate_queue text, released boolean)
    LANGUAGE plpgsql
    AS $$
DECLARE
    free_slot integer;
    capacity integer;
    expired_id bigint;
    transferred boolean := false;
    was_blocked boolean;
    instant timestamptz;
BEGIN
    IF one_waiter THEN
        SELECT l.capacity INTO capacity FROM grail_jobs.key_limits l WHERE digest=k FOR UPDATE SKIP LOCKED;
    ELSE
        SELECT l.capacity INTO capacity FROM grail_jobs.key_limits l WHERE digest=k FOR UPDATE;
    END IF;
    -- The last job may already have removed its key.
    IF NOT FOUND THEN RETURN; END IF;
    instant := clock_timestamp();
    LOOP
        SELECT id,queue,blocked INTO candidate_id,candidate_queue,was_blocked FROM grail_jobs.pending
            WHERE concurrency_key=k AND slot IS NULL AND failed_at IS NULL AND admission_id IS NOT NULL AND available_at<=instant
            AND (NOT one_waiter OR blocked)
            ORDER BY priority,id LIMIT 1 FOR UPDATE SKIP LOCKED;
        EXIT WHEN NOT FOUND;
        -- Find the first gap without allocating a series proportional to the limit.
        SELECT min(s.n) INTO free_slot FROM (
            SELECT 1 AS n UNION ALL
            SELECT slot+1 FROM grail_jobs.pending WHERE concurrency_key=k AND slot IS NOT NULL
        ) s WHERE NOT EXISTS (SELECT FROM grail_jobs.pending p WHERE p.concurrency_key=k AND p.slot=s.n);
        IF free_slot > capacity THEN
            -- Transfer at most one expired reservation per key per call.
            EXIT WHEN transferred;
            transferred := true;
            -- A live lease supersedes the ready reservation timeout.
            SELECT id,slot INTO expired_id,free_slot FROM grail_jobs.pending
                WHERE concurrency_key=k AND slot IS NOT NULL AND
                (CASE WHEN claim_token IS NULL THEN reserved_until ELSE available_at END)<=instant
                ORDER BY slot LIMIT 1 FOR UPDATE SKIP LOCKED;
            IF NOT FOUND THEN
                IF one_waiter THEN
                    released := false;
                    RETURN NEXT;
                END IF;
                EXIT;
            END IF;
            UPDATE grail_jobs.pending SET slot=NULL,reserved_until=NULL,blocked=true,claim_token=NULL
                WHERE id=expired_id;
        END IF;
        UPDATE grail_jobs.pending SET slot=free_slot,reserved_until=instant+reservation_duration,
            available_at=CASE WHEN blocked THEN instant ELSE available_at END,blocked=false
            WHERE id=candidate_id;
        IF one_waiter THEN
            released := true;
            RETURN NEXT;
            RETURN;
        ELSIF was_blocked AND current_setting('grail_jobs.capture_promotions',true)='on' THEN
            PERFORM grail_jobs.record_promotion(k,candidate_id,candidate_queue);
        END IF;
    END LOOP;
    IF one_waiter THEN RETURN; END IF;
    DELETE FROM grail_jobs.pending WHERE concurrency_key=k AND slot IS NULL AND failed_at IS NULL
        AND admission_id IS NOT NULL AND NOT blocked AND discard_on_conflict AND available_at<=instant;
    UPDATE grail_jobs.pending SET blocked=true WHERE concurrency_key=k AND slot IS NULL
        AND failed_at IS NULL AND admission_id IS NOT NULL AND NOT blocked AND available_at<=instant;
END
$$;

CREATE FUNCTION grail_jobs.dispatch_page(text, integer) RETURNS TABLE(id bigint, concurrency_key bytea)
    LANGUAGE plpgsql
    AS $_$
BEGIN
    IF $1 IS NULL THEN
        RETURN QUERY
        SELECT p.id,p.concurrency_key
        FROM grail_jobs.key_limits l JOIN grail_jobs.pending p ON p.concurrency_key=l.digest
        WHERE p.concurrency_key IS NOT NULL AND p.admission_id IS NULL
          AND p.failed_at IS NULL AND p.available_at<=statement_timestamp()
        ORDER BY p.available_at,p.priority,p.id LIMIT $2 FOR UPDATE OF l,p SKIP LOCKED;
    ELSE
        RETURN QUERY
        SELECT p.id,p.concurrency_key
        FROM grail_jobs.key_limits l JOIN grail_jobs.pending p ON p.concurrency_key=l.digest
        WHERE p.queue=$1 AND p.concurrency_key IS NOT NULL AND p.admission_id IS NULL
          AND p.failed_at IS NULL AND p.available_at<=statement_timestamp()
        ORDER BY p.available_at,p.priority,p.id LIMIT $2 FOR UPDATE OF l,p SKIP LOCKED;
    END IF;
END
$_$;

CREATE FUNCTION grail_jobs.dispatch_retry() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE k bytea;
BEGIN
    -- Multi-job retries may overlap on keys even when all job IDs differ.
    FOR k IN SELECT DISTINCT n.concurrency_key FROM updated n JOIN previous p USING (id)
        WHERE n.concurrency_key IS NOT NULL AND n.claim_token IS NULL AND NOT n.blocked
          AND (p.failed_at IS NOT NULL OR p.claim_token IS NOT NULL)
        ORDER BY n.concurrency_key
    LOOP
        PERFORM grail_jobs.dispatch(k);
    END LOOP;
    RETURN NULL;
END
$$;

CREATE FUNCTION grail_jobs.drain_promotions() RETURNS TABLE(digest bytea, job_id bigint, queue text)
    LANGUAGE plpgsql
    AS $$
BEGIN
    PERFORM set_config('grail_jobs.capture_promotions','off',true);
    IF to_regclass('pg_temp.grail_job_promotions') IS NOT NULL THEN
        RETURN QUERY WITH taken AS (
            DELETE FROM pg_temp.grail_job_promotions RETURNING *
        ) SELECT t.digest,t.job_id,t.queue FROM taken t ORDER BY t.ordinal;
    END IF;
END
$$;

CREATE FUNCTION grail_jobs.enqueue_batch_callback(cb jsonb, result jsonb) RETURNS void
    LANGUAGE plpgsql
    AS $$
DECLARE k bytea; inserted_key bytea;
BEGIN
    IF cb IS NULL THEN RETURN; END IF;
    IF cb ? 'Arguments' THEN
        result := result || jsonb_build_object('Arguments',cb->'Arguments');
    END IF;
    IF cb ? 'KeyDigest' THEN
        k := decode(cb->>'KeyDigest','hex');
        PERFORM grail_jobs.reserve_callback_key(k,(cb->>'Limit')::integer);
    END IF;
    INSERT INTO grail_jobs.pending(queue,payload,environment,priority,available_at,
        concurrency_key,concurrency_limit,reservation_duration,discard_on_conflict)
    VALUES(cb->>'Queue',result,cb->'Environment',(cb->>'Priority')::integer,
           coalesce((cb->>'At')::timestamptz,clock_timestamp()),
           k,(cb->>'Limit')::integer,((cb->>'Micros')||' microseconds')::interval,
           coalesce((cb->>'Discard')::boolean,false))
    RETURNING concurrency_key INTO inserted_key;
    -- An application BEFORE INSERT trigger may suppress or redirect the
    -- callback. In that case no deletion trigger frees the reserved key.
    IF k IS NOT NULL AND inserted_key IS DISTINCT FROM k THEN
        DELETE FROM grail_jobs.key_limits WHERE digest=k
            AND NOT EXISTS (SELECT FROM grail_jobs.pending WHERE concurrency_key=k);
    END IF;
END
$$;

CREATE FUNCTION grail_jobs.enqueue_recurring(task_id bigint, due_at timestamp with time zone, expected_schedule text, expected_queue text, following_at timestamp with time zone) RETURNS bigint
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

CREATE FUNCTION grail_jobs.finish_batch(bid bigint) RETURNS boolean
    LANGUAGE plpgsql
    AS $$
BEGIN
    -- Callers already hold the batch lock. This also guards older sweepers.
    IF EXISTS (SELECT FROM grail_jobs.producer_batches WHERE id=bid) THEN
        RETURN false;
    END IF;
    RETURN grail_jobs.complete_batch(bid);
END
$$;

CREATE FUNCTION grail_jobs.complete_batch(bid bigint) RETURNS boolean
    LANGUAGE plpgsql
    AS $$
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

CREATE FUNCTION grail_jobs.fold_batch(bid bigint) RETURNS void
    LANGUAGE plpgsql
    AS $$
DECLARE n bigint; failed_count bigint;
BEGIN
    WITH drained AS (
        DELETE FROM grail_jobs.batch_counts WHERE batch_id=bid AND remaining=0
        RETURNING resolved,failures
    )
    SELECT sum(resolved),sum(failures) INTO n,failed_count FROM drained;
    IF n IS NOT NULL THEN PERFORM grail_jobs.resolve_batch(bid,n,failed_count); END IF;
END
$$;

CREATE FUNCTION grail_jobs.identify_admission() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.failed_at IS NOT NULL OR (NEW.concurrency_key IS NOT NULL AND NEW.slot IS NULL
            AND NOT NEW.blocked AND NEW.available_at > clock_timestamp()) THEN
        NEW.admission_id := NULL;
    ELSE
        NEW.admission_id := nextval('grail_jobs.admission_ids');
    END IF;
    RETURN NEW;
END
$$;

CREATE FUNCTION grail_jobs.identify_failure() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.failed_at IS NULL THEN
        NEW.failure_id := NULL;
    ELSIF TG_OP = 'INSERT' OR OLD.failed_at IS NULL THEN
        NEW.failure_id := nextval('grail_jobs.failure_ids');
    ELSE
        NEW.failure_id := OLD.failure_id;
    END IF;
    RETURN NEW;
END
$$;

CREATE FUNCTION grail_jobs.poll(q text, token text, lease interval, batch_size integer) RETURNS TABLE(job_id bigint, attempt integer, body jsonb, counts jsonb)
    LANGUAGE plpgsql
    AS $$
DECLARE
    instant timestamptz;
    processed integer;
BEGIN
    processed := grail_jobs.dispatch_batch(q,batch_size);
    instant := clock_timestamp();
    RETURN QUERY UPDATE grail_jobs.pending p SET claim_token=token,attempts=p.attempts+1,available_at=instant+lease
        WHERE p.id=(SELECT j.id FROM grail_jobs.pending j
            WHERE j.queue=q AND j.failed_at IS NULL AND j.available_at<=instant
              -- Probe pending_ready once before walking priority order.
              -- A due row may still be blocked, paused or locked.
              AND (SELECT min(d.available_at) FROM grail_jobs.pending d
                   WHERE d.queue=q AND d.failed_at IS NULL)<=instant
              AND (j.concurrency_key IS NULL OR j.slot IS NOT NULL)
              AND NOT EXISTS (SELECT FROM grail_jobs.pauses WHERE queue=q)
            ORDER BY j.priority,j.id LIMIT 1 FOR UPDATE SKIP LOCKED)
        RETURNING p.id,p.attempts,p.payload,p.retry_counts;
    -- A full page may contain only blocked or discarded jobs. Signal the
    -- caller to commit this batch and poll again before declaring idle.
    IF NOT FOUND AND processed=batch_size THEN
        RETURN QUERY SELECT NULL::bigint,0,NULL::jsonb,NULL::jsonb;
    END IF;
END
$$;

CREATE FUNCTION grail_jobs.poll_selected(names text[], sizes integer[], global_priority boolean, token text, lease interval) RETURNS TABLE(selected text, job_id bigint, attempt integer, body jsonb, counts jsonb)
    LANGUAGE plpgsql
    AS $$
DECLARE
    i integer;
    instant timestamptz;
    more boolean := false;
BEGIN
    FOR i IN 1..cardinality(names) LOOP
        IF NOT global_priority OR cardinality(names)=1 THEN
            RETURN QUERY SELECT names[i], p.* FROM grail_jobs.poll(names[i],token,lease,sizes[i]) p;
            IF FOUND THEN RETURN; END IF;
        ELSIF grail_jobs.dispatch_batch(names[i],sizes[i])=sizes[i] THEN
            more := true;
        END IF;
    END LOOP;
    IF NOT global_priority OR cardinality(names)=1 THEN RETURN; END IF;
    instant := clock_timestamp();
    RETURN QUERY UPDATE grail_jobs.pending p
        SET claim_token=token,attempts=p.attempts+1,available_at=instant+lease
        WHERE p.id=(SELECT j.id FROM grail_jobs.pending j
            WHERE j.queue=ANY(names) AND j.failed_at IS NULL AND j.available_at<=instant
              AND (j.concurrency_key IS NULL OR j.slot IS NOT NULL)
              AND j.queue <> ALL(ARRAY(SELECT queue FROM grail_jobs.pauses))
            ORDER BY j.priority,j.id LIMIT 1 FOR UPDATE OF j SKIP LOCKED)
        RETURNING p.queue,p.id,p.attempts,p.payload,p.retry_counts;
    IF NOT FOUND AND more THEN
        RETURN QUERY SELECT ''::text,NULL::bigint,0,NULL::jsonb,NULL::jsonb;
    END IF;
END
$$;

CREATE FUNCTION grail_jobs.record_promotion(k bytea, jid bigint, q text) RETURNS void
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF to_regclass('pg_temp.grail_job_promotions') IS NULL THEN
        CREATE TEMP TABLE grail_job_promotions (
            ordinal bigint GENERATED ALWAYS AS IDENTITY,
            digest bytea NOT NULL,
            job_id bigint NOT NULL,
            queue text NOT NULL
        ) ON COMMIT DELETE ROWS;
    END IF;
    INSERT INTO pg_temp.grail_job_promotions(digest,job_id,queue) VALUES (k,jid,q);
END
$$;

CREATE FUNCTION grail_jobs.reject_batch_change() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    RAISE EXCEPTION 'cannot change batch membership';
END
$$;

CREATE FUNCTION grail_jobs.release_deleted() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE k bytea;
BEGIN
    FOR k IN SELECT DISTINCT concurrency_key FROM deleted WHERE slot IS NOT NULL ORDER BY concurrency_key
    LOOP
        PERFORM grail_jobs.dispatch(k);
    END LOOP;
    RETURN NULL;
END
$$;

CREATE FUNCTION grail_jobs.release_limits() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NOT EXISTS (SELECT FROM deleted WHERE concurrency_key IS NOT NULL) THEN RETURN NULL; END IF;
    PERFORM FROM grail_jobs.key_limits WHERE digest IN (SELECT concurrency_key FROM deleted)
        ORDER BY digest FOR UPDATE;
    DELETE FROM grail_jobs.key_limits l WHERE digest IN (SELECT concurrency_key FROM deleted)
        AND NOT EXISTS (SELECT FROM grail_jobs.pending WHERE concurrency_key=l.digest);
    RETURN NULL;
END
$$;

CREATE FUNCTION grail_jobs.release_retry() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    NEW.slot := NULL;
    NEW.reserved_until := NULL;
    NEW.blocked := false;
    RETURN NEW;
END
$$;

CREATE FUNCTION grail_jobs.remove_batch_jobs() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE g record;
BEGIN
    FOR g IN SELECT batch_id,count(*) AS n FROM deleted WHERE batch_id IS NOT NULL AND failed_at IS NULL
             GROUP BY batch_id ORDER BY batch_id
    LOOP
        PERFORM grail_jobs.resolve_batch(g.batch_id,g.n,0);
    END LOOP;
    RETURN NULL;
END
$$;

CREATE FUNCTION grail_jobs.reserve_callback_key(k bytea, n integer) RETURNS void
    LANGUAGE plpgsql
    SET lock_timeout TO '1ms'
    AS $$
BEGIN
    PERFORM FROM grail_jobs.key_limits WHERE digest=k FOR UPDATE NOWAIT;
    IF NOT FOUND THEN
        INSERT INTO grail_jobs.key_limits(digest,capacity) VALUES (k,n)
        ON CONFLICT(digest) DO UPDATE SET capacity=excluded.capacity WHERE false;
    END IF;
END
$$;

CREATE FUNCTION grail_jobs.reset_retry_counts() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    NEW.retry_counts := '{}';
    RETURN NEW;
END
$$;

CREATE FUNCTION grail_jobs.resolve_batch(bid bigint, n bigint, failures bigint) RETURNS void
    LANGUAGE plpgsql
    AS $$
DECLARE ready boolean;
BEGIN
    UPDATE grail_jobs.batches SET pending=pending-n,failed=failed+failures
    WHERE id=bid RETURNING pending=0 AND started_at IS NOT NULL INTO ready;
    IF ready THEN PERFORM grail_jobs.finish_batch(bid); END IF;
END
$$;

CREATE FUNCTION grail_jobs.stamp_submission() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    NEW.enqueued_at := statement_timestamp();
    NEW.scheduled_at := NEW.available_at;
    RETURN NEW;
END
$$;

CREATE FUNCTION grail_jobs.try_release(k bytea) RETURNS TABLE(jid bigint, queue_name text)
    LANGUAGE plpgsql ROWS 1
    AS $$
DECLARE
    missed boolean := false;
BEGIN
    SELECT candidate_id,candidate_queue INTO jid,queue_name
    FROM grail_jobs.dispatch_key(k,true) WHERE released;
    IF NOT FOUND THEN
        missed := true;
        RAISE SQLSTATE 'GB003';
    END IF;
    RETURN NEXT;
EXCEPTION WHEN SQLSTATE 'GB003' THEN
    IF NOT missed THEN RAISE; END IF;
END
$$;

CREATE FUNCTION grail_jobs.dispatch_batch(batch_size integer) RETURNS integer
    LANGUAGE sql
    AS $$
    SELECT grail_jobs.dispatch_batch(NULL::text,batch_size)
$$;

-- Triggers of the same kind fire in name order.
CREATE TRIGGER account_admission_limits AFTER INSERT ON grail_jobs.pending REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.check_inserted_limits();
CREATE TRIGGER account_batch BEFORE UPDATE OF batch_id ON grail_jobs.pending FOR EACH ROW WHEN ((old.batch_id IS DISTINCT FROM new.batch_id)) EXECUTE FUNCTION grail_jobs.reject_batch_change();
CREATE TRIGGER account_batch_insert AFTER INSERT ON grail_jobs.pending REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.count_inserted();
CREATE TRIGGER admit_inserted AFTER INSERT ON grail_jobs.pending REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.admit_ready();
CREATE TRIGGER batch_failure AFTER UPDATE OF failed_at ON grail_jobs.pending FOR EACH ROW WHEN (((old.batch_id IS NOT NULL) AND (old.failed_at IS NULL) AND (new.failed_at IS NOT NULL))) EXECUTE FUNCTION grail_jobs.count_batch_failure();
CREATE TRIGGER batch_replay BEFORE UPDATE OF failed_at ON grail_jobs.pending FOR EACH ROW WHEN (((old.batch_id IS NOT NULL) AND (old.failed_at IS NOT NULL) AND (new.failed_at IS NULL))) EXECUTE FUNCTION grail_jobs.count_batch_failure();
CREATE TRIGGER dispatch_retry AFTER UPDATE ON grail_jobs.pending REFERENCING OLD TABLE AS previous NEW TABLE AS updated FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.dispatch_retry();
CREATE TRIGGER identify_failure BEFORE INSERT OR UPDATE OF failed_at ON grail_jobs.pending FOR EACH ROW EXECUTE FUNCTION grail_jobs.identify_failure();
CREATE TRIGGER lock_deleted_limits AFTER DELETE ON grail_jobs.pending REFERENCING OLD TABLE AS deleted FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.release_limits();
CREATE TRIGGER release_deleted AFTER DELETE ON grail_jobs.pending REFERENCING OLD TABLE AS deleted FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.release_deleted();
CREATE TRIGGER release_retry BEFORE UPDATE OF failed_at ON grail_jobs.pending FOR EACH ROW WHEN ((new.concurrency_key IS NOT NULL)) EXECUTE FUNCTION grail_jobs.release_retry();
CREATE TRIGGER remove_batch_jobs AFTER DELETE ON grail_jobs.pending REFERENCING OLD TABLE AS deleted FOR EACH STATEMENT EXECUTE FUNCTION grail_jobs.count_batch_delete();
CREATE TRIGGER reset_retry_counts BEFORE UPDATE OF attempts ON grail_jobs.pending FOR EACH ROW WHEN ((new.attempts = 0)) EXECUTE FUNCTION grail_jobs.reset_retry_counts();
CREATE TRIGGER stamp_enqueue BEFORE INSERT ON grail_jobs.pending FOR EACH ROW EXECUTE FUNCTION grail_jobs.stamp_submission();
CREATE TRIGGER stamp_reschedule BEFORE UPDATE OF failed_at ON grail_jobs.pending FOR EACH ROW WHEN (((old.claim_token IS NOT NULL) AND (new.claim_token IS NULL) AND (new.failed_at IS NULL))) EXECUTE FUNCTION grail_jobs.stamp_submission();
CREATE TRIGGER track_admission BEFORE INSERT OR UPDATE OF failed_at, slot ON grail_jobs.pending FOR EACH ROW EXECUTE FUNCTION grail_jobs.identify_admission();

---- create above / drop below ----

-- Never discard existing work or drop application dependencies.
LOCK TABLE grail_jobs.pending,
    grail_jobs.batch_counts,
    grail_jobs.batches,
    grail_jobs.deliveries,
    grail_jobs.key_limits,
    grail_jobs.pauses,
    grail_jobs.processes,
    grail_jobs.recurring_executions,
    grail_jobs.recurring_tasks IN ACCESS EXCLUSIVE MODE;
DO $$
BEGIN
    IF EXISTS (SELECT FROM grail_jobs.pending)
       OR EXISTS (SELECT FROM grail_jobs.batch_counts)
       OR EXISTS (SELECT FROM grail_jobs.batches)
       OR EXISTS (SELECT FROM grail_jobs.deliveries)
       OR EXISTS (SELECT FROM grail_jobs.key_limits)
       OR EXISTS (SELECT FROM grail_jobs.pauses)
       OR EXISTS (SELECT FROM grail_jobs.processes)
       OR EXISTS (SELECT FROM grail_jobs.recurring_executions)
       OR EXISTS (SELECT FROM grail_jobs.recurring_tasks) THEN
        RAISE EXCEPTION 'Drain and archive job data before removing grail_jobs';
    END IF;
END
$$;

DROP VIEW grail_jobs.producer_batches, grail_jobs.batch_status;
DROP TABLE grail_jobs.pending,
    grail_jobs.batch_counts,
    grail_jobs.batches,
    grail_jobs.deliveries,
    grail_jobs.key_limits,
    grail_jobs.pauses,
    grail_jobs.processes,
    grail_jobs.recurring_executions,
    grail_jobs.recurring_tasks;
DROP FUNCTION grail_jobs.add_batch_jobs(),
    grail_jobs.admit_inserted(),
    grail_jobs.admit_ready(),
    grail_jobs.batch_failure(),
    grail_jobs.check_inserted_limits(),
    grail_jobs.claim(q text, token text, lease interval),
    grail_jobs.count_batch_delete(),
    grail_jobs.count_batch_failure(),
    grail_jobs.count_batch_insert(),
    grail_jobs.count_inserted(),
    grail_jobs.dispatch(k bytea),
    grail_jobs.dispatch_batch(q text, batch_size integer),
    grail_jobs.dispatch_due(q text),
    grail_jobs.dispatch_key(k bytea, one_waiter boolean),
    grail_jobs.dispatch_page(text, integer),
    grail_jobs.dispatch_retry(),
    grail_jobs.drain_promotions(),
    grail_jobs.enqueue_batch_callback(cb jsonb, result jsonb),
    grail_jobs.enqueue_recurring(task_id bigint, due_at timestamp with time zone, expected_schedule text, expected_queue text, following_at timestamp with time zone),
    grail_jobs.finish_batch(bid bigint),
    grail_jobs.complete_batch(bid bigint),
    grail_jobs.fold_batch(bid bigint),
    grail_jobs.identify_admission(),
    grail_jobs.identify_failure(),
    grail_jobs.poll(q text, token text, lease interval, batch_size integer),
    grail_jobs.poll_selected(names text[], sizes integer[], global_priority boolean, token text, lease interval),
    grail_jobs.record_promotion(k bytea, jid bigint, q text),
    grail_jobs.reject_batch_change(),
    grail_jobs.release_deleted(),
    grail_jobs.release_limits(),
    grail_jobs.release_retry(),
    grail_jobs.remove_batch_jobs(),
    grail_jobs.reserve_callback_key(k bytea, n integer),
    grail_jobs.reset_retry_counts(),
    grail_jobs.resolve_batch(bid bigint, n bigint, failures bigint),
    grail_jobs.stamp_submission(),
    grail_jobs.try_release(k bytea),
    grail_jobs.dispatch_batch(batch_size integer);
DROP SCHEMA grail_jobs;
