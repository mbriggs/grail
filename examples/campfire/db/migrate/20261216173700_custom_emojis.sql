ALTER TABLE accounts ADD COLUMN restrict_custom_emoji_to_administrators BOOLEAN NOT NULL DEFAULT FALSE;

CREATE TABLE custom_emojis (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    creator_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
    name TEXT NOT NULL UNIQUE,
    image BLOB NOT NULL,
    content_type TEXT NOT NULL CHECK(content_type IN ('image/png','image/gif','image/webp'))
);

---- create above / drop below ----

DROP TABLE custom_emojis;
ALTER TABLE accounts DROP COLUMN restrict_custom_emoji_to_administrators;
