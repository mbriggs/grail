-- From mailbox (1)
CREATE SCHEMA grail_mailbox;

CREATE TABLE grail_mailbox.inbound_emails (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 digest bytea NOT NULL UNIQUE,
 source bytea NOT NULL,
 status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','processing','delivered','bounced','failed')),
 processed_at timestamptz,
 CHECK ((processed_at IS NULL) = (status IN ('pending','processing')))
);
CREATE INDEX inbound_processed ON grail_mailbox.inbound_emails(processed_at)
 WHERE processed_at IS NOT NULL;

---- create above / drop below ----

LOCK TABLE grail_mailbox.inbound_emails IN ACCESS EXCLUSIVE MODE;
DO $$
BEGIN
 IF EXISTS (SELECT FROM grail_mailbox.inbound_emails) THEN
    RAISE EXCEPTION 'Drain and purge inbound mail before rollback';
 END IF;
END $$;
DROP TABLE grail_mailbox.inbound_emails;
DROP SCHEMA grail_mailbox;
