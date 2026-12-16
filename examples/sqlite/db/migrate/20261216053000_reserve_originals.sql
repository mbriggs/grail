CREATE TABLE original_uploads (
    blob_key TEXT PRIMARY KEY,
    reserved_at INTEGER NOT NULL DEFAULT (unixepoch())
) STRICT, WITHOUT ROWID;

---- create above / drop below ----

DROP TABLE original_uploads;
