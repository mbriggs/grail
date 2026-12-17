ALTER TABLE rooms ADD COLUMN messages_count INTEGER NOT NULL DEFAULT 0 CHECK(messages_count >= 0);

-- Repair message counts
UPDATE rooms SET messages_count = (SELECT count(*) FROM messages WHERE room_id = rooms.id);

CREATE TRIGGER count_message AFTER INSERT ON messages
BEGIN
    UPDATE rooms SET messages_count = messages_count + 1 WHERE id = NEW.room_id;
END;

CREATE TRIGGER uncount_message AFTER DELETE ON messages
BEGIN
    UPDATE rooms SET messages_count = messages_count - 1 WHERE id = OLD.room_id;
END;

CREATE TRIGGER move_message AFTER UPDATE OF room_id ON messages
WHEN OLD.room_id <> NEW.room_id
BEGIN
    UPDATE rooms SET messages_count = messages_count - 1 WHERE id = OLD.room_id;
    UPDATE rooms SET messages_count = messages_count + 1 WHERE id = NEW.room_id;
END;

---- create above / drop below ----

DROP TRIGGER move_message;
DROP TRIGGER uncount_message;
DROP TRIGGER count_message;
ALTER TABLE rooms DROP COLUMN messages_count;
