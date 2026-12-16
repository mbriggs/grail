DROP INDEX messages_room;
CREATE INDEX messages_room ON messages(room_id, created_at, id);

---- create above / drop below ----

DROP INDEX messages_room;
CREATE INDEX messages_room ON messages(room_id, id);
