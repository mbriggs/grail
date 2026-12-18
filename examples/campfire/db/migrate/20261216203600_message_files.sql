CREATE TABLE message_files (
    message_id INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
    filename TEXT NOT NULL,
    original BLOB NOT NULL,
    preview BLOB
);

---- create above / drop below ----

DROP TABLE message_files;
