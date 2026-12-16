CREATE TABLE gallery_photos (
    access_token TEXT PRIMARY KEY,
    product_id INTEGER NOT NULL REFERENCES products ON DELETE CASCADE,
    blob_key TEXT NOT NULL UNIQUE,
    filename TEXT NOT NULL
) STRICT, WITHOUT ROWID;

CREATE INDEX gallery_by_product ON gallery_photos(product_id);

---- create above / drop below ----

CREATE TEMP TABLE gallery_guard (empty INTEGER CONSTRAINT gallery_must_be_empty CHECK (empty = 1));
INSERT INTO gallery_guard SELECT NOT EXISTS (SELECT 1 FROM gallery_photos);
DROP TABLE gallery_guard;
DROP TABLE gallery_photos;
