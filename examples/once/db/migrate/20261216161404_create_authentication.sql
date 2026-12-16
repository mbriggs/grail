CREATE TABLE users (
    name TEXT NOT NULL DEFAULT '',
    role TEXT NOT NULL DEFAULT 'member' CHECK (role IN ('member', 'administrator', 'bot')),
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    email_address text NOT NULL UNIQUE,
    password_digest text NOT NULL
);
CREATE TABLE sessions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_digest text NOT NULL UNIQUE,
    expires_at INTEGER NOT NULL
);
CREATE INDEX sessions_user ON sessions(user_id);

---- create above / drop below ----

DROP TABLE sessions;
DROP TABLE users;
