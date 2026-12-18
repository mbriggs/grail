CREATE TABLE mention_keys (
    account_id INTEGER PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    secret BLOB NOT NULL CHECK (length(secret) = 32)
);
INSERT INTO mention_keys SELECT id, randomblob(32) FROM accounts;

---- create above / drop below ----

DROP TABLE mention_keys;
