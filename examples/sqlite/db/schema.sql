CREATE TABLE products (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL CHECK (trim(name) <> ''),
    inventory_count INTEGER NOT NULL CHECK (inventory_count BETWEEN 0 AND 2147483647),
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    lock_version INTEGER NOT NULL DEFAULT 0 CHECK (lock_version >= 0)
, category_id INTEGER REFERENCES categories ON DELETE SET NULL)
;
CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY)
;
CREATE TABLE grail_metadata(key TEXT PRIMARY KEY NOT NULL,value TEXT NOT NULL)
;
CREATE TABLE categories (
    id INTEGER PRIMARY KEY,
    parent_id INTEGER REFERENCES categories ON DELETE SET NULL,
    name TEXT NOT NULL UNIQUE
) STRICT
;
CREATE TABLE warehouses (
    region TEXT COLLATE NOCASE NOT NULL,
    code TEXT NOT NULL,
    PRIMARY KEY(region, code)
) STRICT, WITHOUT ROWID
;
CREATE TABLE placements (
    id INTEGER PRIMARY KEY,
    product_id INTEGER NOT NULL REFERENCES products ON DELETE CASCADE,
    region TEXT COLLATE NOCASE NOT NULL,
    warehouse_code TEXT NOT NULL,
    aisle TEXT NOT NULL,
    FOREIGN KEY(region, warehouse_code) REFERENCES warehouses ON DELETE CASCADE
) STRICT
;
CREATE TABLE grail_cable_topics (
    topic TEXT PRIMARY KEY,
    position INTEGER NOT NULL
) STRICT, WITHOUT ROWID
;
CREATE TABLE grail_cable_messages (
    topic TEXT NOT NULL,
    position INTEGER NOT NULL,
    payload BLOB NOT NULL,
    created_at REAL NOT NULL DEFAULT (unixepoch('subsec')),
    PRIMARY KEY (topic, position)
) STRICT, WITHOUT ROWID
;
CREATE TABLE grail_jobs_pending (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 queue TEXT NOT NULL,
 payload BLOB NOT NULL,
 available_at INTEGER NOT NULL DEFAULT 0,
 attempts INTEGER NOT NULL DEFAULT 0,
 failed_at INTEGER,
 failures INTEGER NOT NULL DEFAULT 0,
 last_error TEXT,
 token TEXT
, readmitted INTEGER NOT NULL DEFAULT 0, priority INTEGER NOT NULL DEFAULT 0
 CHECK(priority BETWEEN -2147483648 AND 2147483647)) STRICT
;
CREATE TABLE product_photos (
    product_id INTEGER PRIMARY KEY REFERENCES products ON DELETE CASCADE,
    blob_key TEXT NOT NULL,
    access_token TEXT NOT NULL UNIQUE
) STRICT, WITHOUT ROWID
;
CREATE TABLE grail_jobs_pauses (
 queue TEXT PRIMARY KEY
) STRICT, WITHOUT ROWID
;
CREATE TABLE grail_jobs_clears (
 singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
 generation INTEGER NOT NULL
) STRICT
;
CREATE INDEX products_by_category ON products(category_id)
;
CREATE UNIQUE INDEX product_at_warehouse ON placements(product_id, region, warehouse_code)
;
CREATE INDEX placements_by_warehouse ON placements(region, warehouse_code)
;
CREATE INDEX grail_cable_expiry ON grail_cable_messages(created_at)
;
CREATE INDEX grail_jobs_oldest ON grail_jobs_pending(queue, id) WHERE failed_at IS NULL
;
CREATE INDEX photos_by_blob ON product_photos(blob_key)
;
CREATE INDEX grail_jobs_priority ON grail_jobs_pending(queue,priority,id,available_at)
 WHERE failed_at IS NULL
;
CREATE INDEX grail_jobs_ready ON grail_jobs_pending(queue,available_at,priority,id)
 WHERE failed_at IS NULL
;
CREATE TRIGGER grail_cable_advance AFTER INSERT ON grail_cable_messages
BEGIN
    INSERT INTO grail_cable_topics(topic,position) VALUES(NEW.topic,NEW.position)
    ON CONFLICT(topic) DO UPDATE SET position=excluded.position;
END
;
CREATE TRIGGER grail_jobs_readmit AFTER UPDATE OF token, failed_at ON grail_jobs_pending
 WHEN (old.token IS NOT NULL OR old.failed_at IS NOT NULL)
 AND new.token IS NULL AND new.failed_at IS NULL
 BEGIN
  UPDATE grail_jobs_pending SET readmitted=coalesce(
    (SELECT generation FROM grail_jobs_clears WHERE singleton=1),0)
  WHERE id=new.id;
 END
;
INSERT INTO schema_migrations(version) VALUES (1);
INSERT INTO schema_migrations(version) VALUES (2);
INSERT INTO schema_migrations(version) VALUES (20261213052433);
INSERT INTO schema_migrations(version) VALUES (20261215134542);
INSERT INTO schema_migrations(version) VALUES (20261215150000);
INSERT INTO schema_migrations(version) VALUES (20261215232014);
INSERT INTO schema_migrations(version) VALUES (20261215232507);
INSERT INTO schema_migrations(version) VALUES (20261215232925);
