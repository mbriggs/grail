ALTER TABLE users ADD COLUMN status TEXT NOT NULL DEFAULT 'active'
    CHECK(status IN ('active','deactivated','banned'));

---- create above / drop below ----

ALTER TABLE users DROP COLUMN status;
