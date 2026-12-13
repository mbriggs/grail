CREATE TABLE grail_cache_entries (
    id INTEGER PRIMARY KEY,
    namespace TEXT NOT NULL,
    key BLOB NOT NULL,
    value BLOB,
    version BLOB,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    refresh_token TEXT,
    refresh_until INTEGER,
    UNIQUE(namespace,key),
    CHECK ((refresh_token IS NULL) = (refresh_until IS NULL)),
    CHECK (value IS NOT NULL OR refresh_token IS NOT NULL)
) STRICT;
CREATE INDEX grail_cache_expiry ON grail_cache_entries(namespace,expires_at);

CREATE TABLE grail_cache_counters (
    namespace TEXT NOT NULL,
    key BLOB NOT NULL,
    value INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    PRIMARY KEY(namespace,key)
) STRICT, WITHOUT ROWID;
CREATE INDEX grail_counter_expiry ON grail_cache_counters(expires_at);

---- create above / drop below ----

DROP TABLE grail_cache_counters;
DROP TABLE grail_cache_entries;
