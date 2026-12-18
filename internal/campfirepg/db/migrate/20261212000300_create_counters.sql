CREATE SCHEMA grail_cache;
CREATE TABLE grail_cache.counters (
    key bytea PRIMARY KEY,
    value bigint NOT NULL,
    expires_at timestamptz NOT NULL
);
CREATE INDEX counters_expiry ON grail_cache.counters (expires_at);

---- create above / drop below ----

DROP TABLE grail_cache.counters;
DROP SCHEMA grail_cache;
