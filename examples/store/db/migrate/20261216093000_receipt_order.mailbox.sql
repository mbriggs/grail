-- From mailbox (2)
DROP INDEX grail_mailbox.inbound_processed;
CREATE INDEX inbound_processed ON grail_mailbox.inbound_emails(processed_at, id)
 WHERE processed_at IS NOT NULL;

---- create above / drop below ----

DROP INDEX grail_mailbox.inbound_processed;
CREATE INDEX inbound_processed ON grail_mailbox.inbound_emails(processed_at)
 WHERE processed_at IS NOT NULL;
