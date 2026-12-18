-- Only administrator pages and webhook delivery need the recoverable token.
-- Keep it out of the user record read for profiles and room participants.
CREATE TABLE bot_credentials (
    user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    token TEXT NOT NULL CHECK (length(token) > 0),
    webhook_url TEXT NOT NULL DEFAULT ''
);

---- create above / drop below ----

DROP TABLE bot_credentials;
