ALTER TABLE grail_oauth.clients ADD COLUMN document boolean DEFAULT false NOT NULL;

---- create above / drop below ----

DELETE FROM grail_oauth.clients WHERE document;
ALTER TABLE grail_oauth.clients DROP COLUMN document;
