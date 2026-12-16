ALTER TABLE avatars ADD COLUMN version INTEGER NOT NULL DEFAULT 0;

---- create above / drop below ----

ALTER TABLE avatars DROP COLUMN version;
