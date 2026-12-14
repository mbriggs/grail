CREATE INDEX grail_cache_age ON grail_cache_entries(namespace, created_at);

---- create above / drop below ----

DROP INDEX grail_cache_age;
