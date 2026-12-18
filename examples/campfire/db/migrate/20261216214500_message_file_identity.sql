---- grail: sqlite-rebuild ----
CREATE TABLE identified_files (
    message_id INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
    filename TEXT NOT NULL,
    preview BLOB,
    media_type TEXT NOT NULL DEFAULT '',
    byte_size INTEGER NOT NULL DEFAULT 0 CHECK (byte_size >= 0),
    playable_size INTEGER CHECK (playable_size > 0),
    file_id TEXT NOT NULL UNIQUE DEFAULT (lower(hex(randomblob(16))))
        CHECK (length(file_id) = 32 AND file_id NOT GLOB '*[^0-9a-f]*')
);
INSERT INTO identified_files(message_id,filename,preview,media_type,byte_size,playable_size)
SELECT message_id,filename,preview,media_type,byte_size,playable_size FROM message_files;
DROP TABLE message_files;
ALTER TABLE identified_files RENAME TO message_files;

---- create above / drop below ----

---- grail: sqlite-rebuild ----
CREATE TABLE original_files (
    message_id INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
    filename TEXT NOT NULL,
    preview BLOB,
    media_type TEXT NOT NULL DEFAULT '',
    byte_size INTEGER NOT NULL DEFAULT 0 CHECK (byte_size >= 0),
    playable_size INTEGER CHECK (playable_size > 0)
);
INSERT INTO original_files SELECT message_id,filename,preview,media_type,byte_size,playable_size FROM message_files;
DROP TABLE message_files;
ALTER TABLE original_files RENAME TO message_files;
