ALTER TABLE sessions ADD COLUMN ip_address TEXT NOT NULL DEFAULT '';
CREATE TABLE bans (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    ip_address TEXT NOT NULL,
    PRIMARY KEY (user_id, ip_address)
);
CREATE INDEX bans_address ON bans(ip_address);
CREATE INDEX messages_by_creator ON messages(creator_id, id);

---- create above / drop below ----

DROP INDEX messages_by_creator;
DROP TABLE bans;
ALTER TABLE sessions DROP COLUMN ip_address;
