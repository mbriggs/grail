-- A version qualifies the value, not the key or the in-flight refresh.
ALTER TABLE grail_cache.entries ADD COLUMN version bytea;

---- create above / drop below ----

-- Dropping the version while preserving its value would make it match
-- every reader. Preserve stable unversioned entries.
LOCK TABLE grail_cache.entries IN ACCESS EXCLUSIVE MODE;
DELETE FROM grail_cache.entries WHERE version IS NOT NULL OR refresh_token IS NOT NULL;
ALTER TABLE grail_cache.entries DROP COLUMN version;
