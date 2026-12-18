ALTER TABLE users ALTER COLUMN email_address DROP NOT NULL;

---- create above / drop below ----

ALTER TABLE users ALTER COLUMN email_address SET NOT NULL;
