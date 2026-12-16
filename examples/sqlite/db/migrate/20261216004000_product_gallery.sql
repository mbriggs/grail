ALTER TABLE products ADD COLUMN gallery TEXT NOT NULL DEFAULT '';

---- create above / drop below ----

ALTER TABLE products DROP COLUMN gallery;
