CREATE TABLE logos (
    account_id INTEGER PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    version TEXT NOT NULL,
    large BLOB NOT NULL,
    small BLOB NOT NULL
);

---- create above / drop below ----

DROP TABLE logos;
