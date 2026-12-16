CREATE TABLE grail_mailbox_inbound_emails (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 digest BLOB NOT NULL UNIQUE CHECK (length(digest)=32),
 source BLOB NOT NULL,
 status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','processing','delivered','bounced','failed')),
 processed_at INTEGER,
 CHECK ((processed_at IS NULL) = (status IN ('pending','processing')))
) STRICT;
CREATE INDEX grail_mailbox_processed ON grail_mailbox_inbound_emails(processed_at,id)
 WHERE processed_at IS NOT NULL;

---- create above / drop below ----

CREATE TEMP TABLE grail_mailbox_guard (empty INTEGER CHECK (empty = 1));
INSERT INTO grail_mailbox_guard SELECT NOT EXISTS (SELECT 1 FROM grail_mailbox_inbound_emails);
DROP TABLE grail_mailbox_guard;
DROP TABLE grail_mailbox_inbound_emails;
