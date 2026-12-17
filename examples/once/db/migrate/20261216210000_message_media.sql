ALTER TABLE message_files ADD COLUMN media_type TEXT NOT NULL DEFAULT '';

---- create above / drop below ----

ALTER TABLE message_files DROP COLUMN media_type;
