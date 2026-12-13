CREATE TABLE products (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL CHECK (trim(name) <> ''),
    inventory_count INTEGER NOT NULL CHECK (inventory_count BETWEEN 0 AND 2147483647),
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    lock_version INTEGER NOT NULL DEFAULT 0 CHECK (lock_version >= 0)
);

---- create above / drop below ----

DROP TABLE products;
