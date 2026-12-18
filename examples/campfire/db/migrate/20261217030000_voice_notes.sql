ALTER TABLE accounts ADD COLUMN voice_notes_enabled BOOLEAN NOT NULL DEFAULT TRUE;

---- create above / drop below ----

ALTER TABLE accounts DROP COLUMN voice_notes_enabled;
