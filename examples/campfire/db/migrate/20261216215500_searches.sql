CREATE TABLE searches (
    id INTEGER PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    query TEXT NOT NULL,
    UNIQUE(user_id, query)
);
CREATE INDEX recent_searches ON searches(user_id, id DESC);

CREATE TRIGGER trim_recent_searches AFTER INSERT ON searches
BEGIN
    DELETE FROM searches WHERE user_id = NEW.user_id AND id < (
        SELECT id FROM searches WHERE user_id = NEW.user_id
        ORDER BY id DESC LIMIT 1 OFFSET 9
    );
END;

---- create above / drop below ----

DROP TABLE searches;
