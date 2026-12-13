ALTER TABLE accounts ADD COLUMN verify_email_addresses boolean NOT NULL DEFAULT false;

CREATE TABLE email_verifications (
    token_digest text PRIMARY KEY,
    email_address text NOT NULL,
    expires_at timestamptz NOT NULL DEFAULT (now() + interval '24 hours')
);
CREATE INDEX email_verifications_expiry ON email_verifications (expires_at);

---- create above / drop below ----

DROP TABLE email_verifications;
ALTER TABLE accounts DROP COLUMN verify_email_addresses;
