ALTER TABLE grail_oauth_clients ADD COLUMN document boolean DEFAULT false NOT NULL;

---- create above / drop below ----

DELETE FROM grail_oauth_clients WHERE document;
ALTER TABLE grail_oauth_clients DROP COLUMN document;
