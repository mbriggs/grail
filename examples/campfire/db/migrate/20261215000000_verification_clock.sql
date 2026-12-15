ALTER TABLE email_verifications ALTER COLUMN expires_at SET DEFAULT (clock_timestamp() + interval '24 hours');

---- create above / drop below ----

ALTER TABLE email_verifications ALTER COLUMN expires_at SET DEFAULT (now() + interval '24 hours');
