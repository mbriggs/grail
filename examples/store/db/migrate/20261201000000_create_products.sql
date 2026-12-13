CREATE TABLE products (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL CHECK (btrim(name) <> ''),
    inventory_count integer NOT NULL DEFAULT 0 CHECK (inventory_count >= 0),
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL
);

---- create above / drop below ----

DROP TABLE products;
