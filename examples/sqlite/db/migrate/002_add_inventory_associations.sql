CREATE TABLE categories (
    id INTEGER PRIMARY KEY,
    parent_id INTEGER REFERENCES categories ON DELETE SET NULL,
    name TEXT NOT NULL UNIQUE
) STRICT;

ALTER TABLE products ADD COLUMN category_id INTEGER REFERENCES categories ON DELETE SET NULL;
CREATE INDEX products_by_category ON products(category_id);

CREATE TABLE warehouses (
    region TEXT COLLATE NOCASE NOT NULL,
    code TEXT NOT NULL,
    PRIMARY KEY(region, code)
) STRICT, WITHOUT ROWID;

CREATE TABLE placements (
    id INTEGER PRIMARY KEY,
    product_id INTEGER NOT NULL REFERENCES products ON DELETE CASCADE,
    region TEXT COLLATE NOCASE NOT NULL,
    warehouse_code TEXT NOT NULL,
    aisle TEXT NOT NULL,
    FOREIGN KEY(region, warehouse_code) REFERENCES warehouses ON DELETE CASCADE
) STRICT;
CREATE UNIQUE INDEX product_at_warehouse ON placements(product_id, region, warehouse_code);
CREATE INDEX placements_by_warehouse ON placements(region, warehouse_code);

---- create above / drop below ----

DROP TABLE placements;
DROP TABLE warehouses;
DROP INDEX products_by_category;
ALTER TABLE products DROP COLUMN category_id;
DROP TABLE categories;
