ALTER TABLE grail_oauth_clients ADD COLUMN confidential boolean NOT NULL DEFAULT false;
ALTER TABLE grail_oauth_clients ADD COLUMN machine boolean NOT NULL DEFAULT false;
ALTER TABLE grail_oauth_clients ADD COLUMN introspects text NOT NULL DEFAULT '';

CREATE TABLE grail_oauth_client_secrets (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    client_id INTEGER NOT NULL REFERENCES grail_oauth_clients(id) ON DELETE CASCADE,
    digest text NOT NULL UNIQUE,
    created_at INTEGER NOT NULL,
    -- The current secret has none.
    expires_at INTEGER
);
CREATE INDEX grail_oauth_client_secrets_client ON grail_oauth_client_secrets(client_id);
CREATE INDEX grail_oauth_client_secrets_expiry ON grail_oauth_client_secrets(expires_at);

-- Tokens without a user have no refresh token to expire by.
CREATE INDEX grail_oauth_tokens_machine_expiry ON grail_oauth_tokens(access_expires_at) WHERE connection_id IS NULL;

---- create above / drop below ----

DROP INDEX grail_oauth_tokens_machine_expiry;
DROP TABLE grail_oauth_client_secrets;
DELETE FROM grail_oauth_clients WHERE confidential;
ALTER TABLE grail_oauth_clients DROP COLUMN introspects;
ALTER TABLE grail_oauth_clients DROP COLUMN machine;
ALTER TABLE grail_oauth_clients DROP COLUMN confidential;
