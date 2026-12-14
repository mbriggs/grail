ALTER TABLE accounts ADD COLUMN restrict_custom_emoji_to_administrators boolean NOT NULL DEFAULT false;

CREATE TABLE custom_emojis (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    creator_id bigint REFERENCES users ON DELETE SET NULL,
    name text COLLATE "C" NOT NULL UNIQUE CHECK (name ~ '^[a-z0-9_+-]{1,14}$'),
    image bytea NOT NULL CHECK (octet_length(image) BETWEEN 1 AND 131072),
    content_type text NOT NULL CHECK (content_type IN ('image/png', 'image/gif', 'image/webp')),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX custom_emojis_creator ON custom_emojis (creator_id);

---- create above / drop below ----

DROP TABLE custom_emojis;
ALTER TABLE accounts DROP COLUMN restrict_custom_emoji_to_administrators;
