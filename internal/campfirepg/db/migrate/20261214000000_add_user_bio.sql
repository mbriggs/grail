ALTER TABLE users ADD COLUMN bio text NOT NULL DEFAULT '';

---- create above / drop below ----

ALTER TABLE users DROP COLUMN bio;
