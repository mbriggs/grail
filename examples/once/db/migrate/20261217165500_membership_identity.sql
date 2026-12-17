---- grail: sqlite-rebuild ----
-- A new membership must not authorize a download started before removal.
CREATE TABLE new_memberships (
    room_id INTEGER NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    involvement TEXT NOT NULL DEFAULT 'mentions',
    unread_at INTEGER,
    access_id TEXT NOT NULL DEFAULT (lower(hex(randomblob(16)))),
    PRIMARY KEY (room_id, user_id)
);
INSERT INTO new_memberships(room_id,user_id,involvement,unread_at)
    SELECT room_id,user_id,involvement,unread_at FROM memberships;
DROP TABLE memberships;
ALTER TABLE new_memberships RENAME TO memberships;
CREATE INDEX memberships_user ON memberships(user_id, room_id);

---- create above / drop below ----

ALTER TABLE memberships DROP COLUMN access_id;
