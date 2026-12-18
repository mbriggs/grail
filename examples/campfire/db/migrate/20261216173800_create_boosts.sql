CREATE TABLE boosts (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    booster_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    content TEXT NOT NULL CHECK(length(content) BETWEEN 1 AND 16),
    created_at INTEGER NOT NULL
);
CREATE INDEX boosts_message ON boosts(message_id, created_at, id);
CREATE INDEX boosts_booster ON boosts(booster_id);

---- create above / drop below ----

DROP TABLE boosts;
