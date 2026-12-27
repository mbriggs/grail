---- tern: disable-tx ----
-- Tokens without a user have no refresh token to expire by. Every API request reads this
-- table, so don't hold it up. If this fails halfway, drop the index before trying again.
CREATE INDEX CONCURRENTLY tokens_machine_expiry ON grail_oauth.tokens(access_expires_at) WHERE connection_id IS NULL;

---- create above / drop below ----

---- tern: disable-tx ----
DROP INDEX CONCURRENTLY grail_oauth.tokens_machine_expiry;
