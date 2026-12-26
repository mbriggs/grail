-- What an agent asked for once. A row without a result is a call under way, which its
-- holder has until held_until.
CREATE TABLE grail_mcp_requests (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    actor text NOT NULL,
    kind text NOT NULL,
    request_id text NOT NULL,
    tool text NOT NULL,
    args text NOT NULL,
    holder text NOT NULL,
    held_until INTEGER NOT NULL,
    result text,
    created_at INTEGER NOT NULL,
    UNIQUE (actor, kind, request_id)
);
CREATE INDEX grail_mcp_requests_created ON grail_mcp_requests(created_at);

---- create above / drop below ----

DROP TABLE grail_mcp_requests;
