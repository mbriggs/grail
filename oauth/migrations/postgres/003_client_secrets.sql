ALTER TABLE grail_oauth.clients
    ADD COLUMN confidential boolean DEFAULT false NOT NULL,
    ADD COLUMN machine boolean DEFAULT false NOT NULL,
    ADD COLUMN introspects text DEFAULT '' NOT NULL;

CREATE TABLE grail_oauth.client_secrets (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    client_id bigint NOT NULL REFERENCES grail_oauth.clients(id) ON DELETE CASCADE,
    digest text NOT NULL UNIQUE,
    created_at bigint NOT NULL,
    -- The current secret has none.
    expires_at bigint
);
CREATE INDEX client_secrets_client ON grail_oauth.client_secrets(client_id);
CREATE INDEX client_secrets_expiry ON grail_oauth.client_secrets(expires_at);

---- create above / drop below ----

DROP TABLE grail_oauth.client_secrets;
DELETE FROM grail_oauth.clients WHERE confidential;
ALTER TABLE grail_oauth.clients DROP COLUMN introspects, DROP COLUMN machine, DROP COLUMN confidential;
