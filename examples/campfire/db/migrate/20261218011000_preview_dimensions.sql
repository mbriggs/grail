-- Keep timeline reads independent of the encoded preview bytes.
ALTER TABLE message_files ADD COLUMN preview_width INTEGER NOT NULL DEFAULT 0;
ALTER TABLE message_files ADD COLUMN preview_height INTEGER NOT NULL DEFAULT 0;

---- create above / drop below ----

ALTER TABLE message_files DROP COLUMN preview_height;
ALTER TABLE message_files DROP COLUMN preview_width;
