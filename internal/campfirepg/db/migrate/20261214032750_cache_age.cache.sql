-- From cache (4)
CREATE INDEX entries_age ON grail_cache.entries(namespace, created_at);

---- create above / drop below ----

DROP INDEX grail_cache.entries_age;
