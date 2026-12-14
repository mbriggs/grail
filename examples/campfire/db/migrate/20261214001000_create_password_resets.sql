CREATE TABLE password_resets (
    token_digest text PRIMARY KEY,
    user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    expires_at timestamptz NOT NULL DEFAULT (clock_timestamp() + interval '15 minutes')
);
CREATE INDEX password_resets_expiry ON password_resets (expires_at);
CREATE INDEX password_resets_user ON password_resets (user_id);

-- Revoke sibling links even for credential changes outside the profile form.
CREATE FUNCTION invalidate_password_resets() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM password_resets WHERE user_id = NEW.id;
    RETURN NULL;
END;
$$;
CREATE TRIGGER invalidate_password_resets AFTER UPDATE ON users
    FOR EACH ROW WHEN (OLD.password_digest IS DISTINCT FROM NEW.password_digest
        OR OLD.email_address IS DISTINCT FROM NEW.email_address
        OR NEW.status <> 'active' OR NEW.role = 'bot')
    EXECUTE FUNCTION invalidate_password_resets();

---- create above / drop below ----

DROP TRIGGER invalidate_password_resets ON users;
DROP FUNCTION invalidate_password_resets();
DROP TABLE password_resets;
