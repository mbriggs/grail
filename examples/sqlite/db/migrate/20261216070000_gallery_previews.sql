ALTER TABLE original_uploads ADD COLUMN preview BLOB;
ALTER TABLE gallery_photos ADD COLUMN preview BLOB;

---- create above / drop below ----

CREATE TEMP TABLE preview_guard (empty INTEGER CONSTRAINT remote_photos_must_be_empty CHECK (empty = 1));
INSERT INTO preview_guard SELECT NOT EXISTS (SELECT 1 FROM gallery_photos WHERE preview IS NOT NULL)
 AND NOT EXISTS (SELECT 1 FROM original_uploads WHERE preview IS NOT NULL);
DROP TABLE preview_guard;
ALTER TABLE gallery_photos DROP COLUMN preview;
ALTER TABLE original_uploads DROP COLUMN preview;
