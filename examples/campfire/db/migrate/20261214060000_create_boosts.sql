CREATE TABLE boosts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    message_id bigint NOT NULL REFERENCES messages ON DELETE CASCADE,
    booster_id bigint NOT NULL REFERENCES users,
    content text NOT NULL CHECK (char_length(content) BETWEEN 1 AND 16 AND btrim(content) <> ''),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX boosts_by_message ON boosts (message_id, created_at, id);
CREATE INDEX boosts_by_booster ON boosts (booster_id);

---- create above / drop below ----

DROP TABLE boosts;
