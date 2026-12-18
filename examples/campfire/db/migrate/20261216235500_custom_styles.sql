CREATE TABLE custom_styles (
    account_id INTEGER PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    version TEXT NOT NULL,
    css TEXT NOT NULL
);

---- create above / drop below ----

DROP TABLE custom_styles;
