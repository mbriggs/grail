-- A deleted destination may be imported again. Each key names exactly
-- one local record, including when several source rooms fold into one.
CREATE TABLE import_origins (
    key TEXT PRIMARY KEY NOT NULL,
    user_id INTEGER REFERENCES users(id) ON DELETE CASCADE,
    room_id INTEGER REFERENCES rooms(id) ON DELETE CASCADE,
    message_id INTEGER REFERENCES messages(id) ON DELETE CASCADE,
    CHECK ((user_id IS NOT NULL) + (room_id IS NOT NULL) + (message_id IS NOT NULL) = 1)
);
CREATE INDEX imported_users ON import_origins(user_id);
CREATE INDEX imported_rooms ON import_origins(room_id);
CREATE INDEX imported_messages ON import_origins(message_id);

---- create above / drop below ----

DROP TABLE import_origins;
