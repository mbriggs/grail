CREATE TABLE barcodes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    pack_id INTEGER NOT NULL REFERENCES packs ON DELETE CASCADE,
    code TEXT NOT NULL CHECK (length(code) BETWEEN 1 AND 32 AND code NOT GLOB '*[^0-9]*')
) STRICT;
CREATE INDEX barcodes_by_pack ON barcodes(pack_id);

---- create above / drop below ----

DROP TABLE barcodes;
