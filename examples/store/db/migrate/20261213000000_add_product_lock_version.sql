ALTER TABLE products ADD COLUMN lock_version bigint NOT NULL DEFAULT 0 CHECK (lock_version >= 0);

---- create above / drop below ----

ALTER TABLE products DROP COLUMN lock_version;
