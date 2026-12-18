ALTER TABLE accounts ADD COLUMN restrict_room_creation BOOLEAN NOT NULL DEFAULT FALSE;

---- create above / drop below ----

ALTER TABLE accounts DROP COLUMN restrict_room_creation;
