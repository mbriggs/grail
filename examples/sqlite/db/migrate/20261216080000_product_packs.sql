CREATE TABLE packs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    product_id INTEGER NOT NULL REFERENCES products ON DELETE CASCADE,
    label TEXT NOT NULL CHECK (trim(label) <> ''),
    units INTEGER NOT NULL CHECK (units BETWEEN 1 AND 2147483647)
) STRICT;
CREATE INDEX packs_by_product ON packs(product_id);

---- create above / drop below ----

DROP TABLE packs;
