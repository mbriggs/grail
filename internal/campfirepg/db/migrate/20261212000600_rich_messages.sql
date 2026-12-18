-- body remains plain text for search and for existing clients.
ALTER TABLE messages
    DROP CONSTRAINT messages_body_check,
    DROP COLUMN search_document,
    ADD COLUMN body_html text NOT NULL DEFAULT '',
    ADD COLUMN filename text NOT NULL DEFAULT '',
    ADD COLUMN byte_size bigint NOT NULL DEFAULT 0 CHECK (byte_size >= 0),
    ADD COLUMN has_preview boolean NOT NULL DEFAULT false,
    ADD CHECK (btrim(body) <> '' OR filename <> '');
-- PostgreSQL treats moon.jpg as one host token. Index the individual
-- words too, so searching for moon finds an uncaptioned image.
ALTER TABLE messages ADD COLUMN search_document tsvector GENERATED ALWAYS AS
    (to_tsvector('simple', coalesce(nullif(body, ''), filename || ' ' || translate(filename, '.-_', '   ')))) STORED;
CREATE INDEX messages_search ON messages USING gin(search_document);

-- Keep file bytes out of every timeline and search result.
CREATE TABLE message_files (
    message_id bigint PRIMARY KEY REFERENCES messages ON DELETE CASCADE,
    original bytea NOT NULL,
    preview bytea
);

---- create above / drop below ----

DROP TABLE message_files;
UPDATE messages SET body = filename WHERE btrim(body) = '';
ALTER TABLE messages DROP COLUMN search_document;
ALTER TABLE messages
    DROP COLUMN body_html, DROP COLUMN filename, DROP COLUMN byte_size,
    DROP COLUMN has_preview,
    ADD CONSTRAINT messages_body_check CHECK (btrim(body) <> '');
ALTER TABLE messages ADD COLUMN search_document tsvector GENERATED ALWAYS AS
    (to_tsvector('simple', body)) STORED;
CREATE INDEX messages_search ON messages USING gin(search_document);
