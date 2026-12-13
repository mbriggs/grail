-- The simple dictionary can keep quotes attached to words under LC_CTYPE=C
-- and parse a dotted filename as a single host name. Split punctuation
-- before tokenizing both rich-text bodies and the filename fallback.
-- Rebuilding the stored column also reindexes messages already in the room.
ALTER TABLE messages DROP COLUMN search_document;
ALTER TABLE messages ADD COLUMN search_document tsvector GENERATED ALWAYS AS (
    to_tsvector('simple', regexp_replace(coalesce(nullif(body, ''), filename),
        '[[:punct:]“”‘’–—…•]+', ' ', 'g'))
) STORED;
CREATE INDEX messages_search ON messages USING gin(search_document);

---- create above / drop below ----

ALTER TABLE messages DROP COLUMN search_document;
ALTER TABLE messages ADD COLUMN search_document tsvector GENERATED ALWAYS AS
    (to_tsvector('simple', coalesce(nullif(body, ''), filename || ' ' || translate(filename, '.-_', '   ')))) STORED;
CREATE INDEX messages_search ON messages USING gin(search_document);
