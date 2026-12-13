-- From job (10)
CREATE TABLE grail_jobs.processes (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    supervisor text NOT NULL,
    name text NOT NULL,
    kind text NOT NULL,
    hostname text NOT NULL,
    pid integer NOT NULL,
    concurrency integer NOT NULL,
    active integer NOT NULL DEFAULT 0,
    started_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    heartbeat_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    expires_at timestamptz NOT NULL
);
CREATE INDEX processes_expiry ON grail_jobs.processes(expires_at,id);

---- create above / drop below ----

DO $$
BEGIN
    LOCK TABLE grail_jobs.processes IN ACCESS EXCLUSIVE MODE;
    IF EXISTS (SELECT FROM grail_jobs.processes WHERE expires_at>clock_timestamp()) THEN
        RAISE EXCEPTION 'stop supervisors before rolling back process registration';
    END IF;
END
$$;
DROP TABLE grail_jobs.processes;
