CREATE TABLE product_photos (
    product_id INTEGER PRIMARY KEY REFERENCES products ON DELETE CASCADE,
    blob_key TEXT NOT NULL,
    access_token TEXT NOT NULL UNIQUE
) STRICT, WITHOUT ROWID;

CREATE INDEX photos_by_blob ON product_photos(blob_key);

---- create above / drop below ----

DROP TABLE product_photos;
