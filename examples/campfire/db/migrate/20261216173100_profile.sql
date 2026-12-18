ALTER TABLE users ADD COLUMN bio TEXT NOT NULL DEFAULT '';

---- create above / drop below ----

ALTER TABLE users DROP COLUMN bio;
