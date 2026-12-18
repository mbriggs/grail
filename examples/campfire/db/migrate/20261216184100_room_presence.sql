ALTER TABLE memberships ADD COLUMN unread_at INTEGER;
CREATE TABLE visits (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    room_id INTEGER NOT NULL,
    user_id INTEGER NOT NULL,
    session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    present_until INTEGER,
    FOREIGN KEY (room_id, user_id) REFERENCES memberships(room_id, user_id) ON DELETE CASCADE
);
CREATE INDEX visits_membership ON visits(room_id, user_id, present_until);
CREATE INDEX visits_session ON visits(session_id);

---- create above / drop below ----

DROP TABLE visits;
ALTER TABLE memberships DROP COLUMN unread_at;
