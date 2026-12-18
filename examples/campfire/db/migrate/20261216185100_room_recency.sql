ALTER TABLE rooms ADD COLUMN updated_at INTEGER NOT NULL DEFAULT 0;

UPDATE rooms SET updated_at = coalesce((
    SELECT max(created_at) FROM messages WHERE room_id = rooms.id
), 0) WHERE type = 'Rooms::Direct';

---- create above / drop below ----

ALTER TABLE rooms DROP COLUMN updated_at;
