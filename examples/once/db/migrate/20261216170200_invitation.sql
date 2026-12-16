CREATE TABLE invitations (
    account_id INTEGER PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    code TEXT NOT NULL UNIQUE
);
INSERT INTO invitations SELECT id, lower(hex(randomblob(12))) FROM accounts;

---- create above / drop below ----

DROP TABLE invitations;
