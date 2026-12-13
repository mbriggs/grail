-- From cable (2)
-- SQL and Go publishers share one per-topic ordering and commit boundary.
CREATE FUNCTION grail_cable.broadcast(text, bytea) RETURNS bigint
LANGUAGE plpgsql AS $$
DECLARE
    next_position bigint;
BEGIN
    IF $1 IS NULL OR octet_length(convert_to($1, 'UTF8')) NOT BETWEEN 1 AND 1024 THEN
        RAISE EXCEPTION 'invalid cable topic' USING ERRCODE = '22023';
    END IF;
    INSERT INTO grail_cable.topics AS t (topic, position) VALUES ($1, 1)
    ON CONFLICT (topic) DO UPDATE SET position = t.position + 1
    RETURNING position INTO next_position;
    INSERT INTO grail_cable.messages (topic, position, payload)
    VALUES ($1, next_position, coalesce($2, ''::bytea));
    PERFORM pg_notify('grail_cable', $1);
    RETURN next_position;
END;
$$;

---- create above / drop below ----

DROP FUNCTION grail_cable.broadcast(text, bytea);
