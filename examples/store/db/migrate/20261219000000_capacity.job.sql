-- From job (6)
CREATE OR REPLACE FUNCTION grail_jobs.check_inserted_limits() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NOT EXISTS (SELECT FROM inserted WHERE concurrency_key IS NOT NULL) THEN RETURN NULL; END IF;
    INSERT INTO grail_jobs.key_limits(digest,capacity)
        SELECT concurrency_key,min(concurrency_limit) FROM inserted
        WHERE concurrency_key IS NOT NULL GROUP BY concurrency_key ORDER BY concurrency_key
        ON CONFLICT(digest) DO UPDATE SET capacity=excluded.capacity;
    IF EXISTS (SELECT FROM inserted i JOIN grail_jobs.key_limits l ON l.digest=i.concurrency_key
               WHERE i.concurrency_limit<>l.capacity) THEN
        RAISE EXCEPTION 'Inconsistent concurrency limits for a shared job key';
    END IF;
    RETURN NULL;
END
$$;

---- create above / drop below ----

CREATE OR REPLACE FUNCTION grail_jobs.check_inserted_limits() RETURNS trigger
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
