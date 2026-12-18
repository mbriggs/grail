CREATE TABLE import_runs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    creator_id INTEGER NOT NULL REFERENCES users(id),
    byte_size INTEGER NOT NULL CHECK(byte_size >= 0),
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK(status IN ('pending','processing','completed','failed')),
    source TEXT NOT NULL DEFAULT '',
    failure TEXT NOT NULL DEFAULT '',
    rooms_total INTEGER NOT NULL DEFAULT 0,
    rooms_imported INTEGER NOT NULL DEFAULT 0,
    attempt INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL,
    CHECK((status='failed') = (failure<>'') AND rooms_imported BETWEEN 0 AND rooms_total)
);
CREATE INDEX active_imports ON import_runs(status,updated_at);

CREATE TABLE import_parts (
    import_run_id INTEGER NOT NULL REFERENCES import_runs(id) ON DELETE CASCADE,
    position INTEGER NOT NULL,
    data BLOB NOT NULL,
    PRIMARY KEY(import_run_id,position)
) WITHOUT ROWID;

---- create above / drop below ----

DROP TABLE import_parts;
DROP TABLE import_runs;
