CREATE TABLE grail_oauth_clients (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    public_id text NOT NULL UNIQUE,
    name text NOT NULL,
    redirect_uris text NOT NULL,
    scopes text NOT NULL,
    trusted boolean NOT NULL,
    registered boolean NOT NULL,
    created_at INTEGER NOT NULL,
    approved_at INTEGER
);

CREATE TABLE grail_oauth_connections (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    client_id INTEGER NOT NULL REFERENCES grail_oauth_clients(id) ON DELETE CASCADE,
    user_id INTEGER NOT NULL,
    resource text NOT NULL,
    scopes text NOT NULL,
    created_at INTEGER NOT NULL,
    used_at INTEGER,
    ended_at INTEGER,
    end_reason text
);
CREATE INDEX grail_oauth_connections_user ON grail_oauth_connections(user_id, client_id);
CREATE INDEX grail_oauth_connections_client ON grail_oauth_connections(client_id);

CREATE TABLE grail_oauth_codes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    connection_id INTEGER NOT NULL REFERENCES grail_oauth_connections(id) ON DELETE CASCADE,
    digest text NOT NULL UNIQUE,
    redirect_uri text NOT NULL,
    challenge text NOT NULL,
    expires_at INTEGER NOT NULL,
    used_at INTEGER
);
CREATE INDEX grail_oauth_codes_connection ON grail_oauth_codes(connection_id);

-- A token that a client gets for itself has no connection.
CREATE TABLE grail_oauth_tokens (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    connection_id INTEGER REFERENCES grail_oauth_connections(id) ON DELETE CASCADE,
    client_id INTEGER NOT NULL REFERENCES grail_oauth_clients(id) ON DELETE CASCADE,
    resource text NOT NULL,
    scopes text NOT NULL,
    access_digest text NOT NULL UNIQUE,
    access_expires_at INTEGER NOT NULL,
    refresh_digest text UNIQUE,
    refresh_expires_at INTEGER,
    refreshed_at INTEGER,
    -- The token that this one replaced.
    previous_id INTEGER,
    created_at INTEGER NOT NULL
);
CREATE INDEX grail_oauth_tokens_connection ON grail_oauth_tokens(connection_id);
CREATE INDEX grail_oauth_tokens_client ON grail_oauth_tokens(client_id);
CREATE INDEX grail_oauth_tokens_expiry ON grail_oauth_tokens(refresh_expires_at);

---- create above / drop below ----

DROP TABLE grail_oauth_tokens;
DROP TABLE grail_oauth_codes;
DROP TABLE grail_oauth_connections;
DROP TABLE grail_oauth_clients;
