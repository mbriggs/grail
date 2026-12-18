ALTER TABLE message_files ADD COLUMN playable_size INTEGER CHECK (playable_size > 0);

CREATE TABLE message_video_parts (
    message_id INTEGER NOT NULL REFERENCES message_files(message_id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    data BLOB NOT NULL CHECK (length(data) BETWEEN 1 AND 1048576),
    PRIMARY KEY (message_id, position)
) WITHOUT ROWID;

---- create above / drop below ----

DROP TABLE message_video_parts;
UPDATE message_files SET preview = NULL WHERE media_type LIKE 'video/%';
ALTER TABLE message_files DROP COLUMN playable_size;
