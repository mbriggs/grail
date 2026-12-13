CREATE TABLE subscribers (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    product_id bigint NOT NULL REFERENCES products(id) ON DELETE CASCADE,
    email text NOT NULL CHECK (email <> ''),
    token text NOT NULL UNIQUE DEFAULT gen_random_uuid()::text,
    created_at timestamptz NOT NULL,
    UNIQUE (product_id, email)
);

---- create above / drop below ----

DROP TABLE subscribers;
