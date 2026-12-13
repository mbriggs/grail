CREATE TABLE searches (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    query text NOT NULL CHECK (octet_length(query) BETWEEN 1 AND 1024),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (user_id, query)
);
CREATE INDEX searches_by_user_recency ON searches(user_id, updated_at DESC, id DESC);

---- create above / drop below ----

DROP TABLE searches;
