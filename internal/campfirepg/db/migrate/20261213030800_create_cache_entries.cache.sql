-- From cache (2)
CREATE TABLE grail_cache.entries (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    namespace text NOT NULL,
    key bytea NOT NULL,
    value bytea,
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    expires_at timestamptz NOT NULL,
    refresh_token text,
    refresh_until timestamptz,
    UNIQUE(namespace, key),
    CHECK ((refresh_token IS NULL) = (refresh_until IS NULL)),
    CHECK (value IS NOT NULL OR refresh_token IS NOT NULL)
);
CREATE INDEX entries_expiration ON grail_cache.entries(namespace, expires_at);
CREATE INDEX entries_fifo ON grail_cache.entries(namespace, id);

---- create above / drop below ----

DROP TABLE grail_cache.entries;
