-- Previous originals were capped at one MiB, so each fits in one part.
ALTER TABLE message_files ADD COLUMN byte_size INTEGER NOT NULL DEFAULT 0 CHECK (byte_size >= 0);
UPDATE message_files SET byte_size = length(original);

CREATE TABLE message_file_parts (
    message_id INTEGER NOT NULL REFERENCES message_files(message_id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    data BLOB NOT NULL CHECK (length(data) BETWEEN 1 AND 1048576),
    PRIMARY KEY (message_id, position)
) WITHOUT ROWID;
INSERT INTO message_file_parts SELECT message_id, 0, original FROM message_files WHERE byte_size > 0;
ALTER TABLE message_files DROP COLUMN original;

---- create above / drop below ----

-- Refuse a downgrade that would truncate a multi-part original.
CREATE TEMP TABLE single_part_only (size INTEGER CHECK (size <= 1048576));
INSERT INTO single_part_only SELECT max(byte_size) FROM message_files;
DROP TABLE single_part_only;
ALTER TABLE message_files ADD COLUMN original BLOB NOT NULL DEFAULT x'';
UPDATE message_files SET original = (SELECT data FROM message_file_parts
    WHERE message_id = message_files.message_id AND position = 0) WHERE byte_size > 0;
DROP TABLE message_file_parts;
ALTER TABLE message_files DROP COLUMN byte_size;
