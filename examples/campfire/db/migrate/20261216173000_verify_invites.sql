ALTER TABLE accounts ADD COLUMN verify_email_addresses BOOLEAN NOT NULL DEFAULT FALSE;

---- create above / drop below ----

ALTER TABLE accounts DROP COLUMN verify_email_addresses;
