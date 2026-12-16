-- Presentation belongs to this product's attachment, even for a shared original.
ALTER TABLE product_photos ADD COLUMN filename TEXT NOT NULL DEFAULT 'photo';
ALTER TABLE product_photos ADD COLUMN caption TEXT NOT NULL DEFAULT '';

---- create above / drop below ----

ALTER TABLE product_photos DROP COLUMN caption;
ALTER TABLE product_photos DROP COLUMN filename;
