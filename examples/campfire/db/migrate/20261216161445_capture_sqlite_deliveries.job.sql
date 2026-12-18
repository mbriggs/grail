-- From job (14)
CREATE TABLE grail_jobs_deliveries (
 job_id INTEGER PRIMARY KEY,
 recipient TEXT NOT NULL,
 subject TEXT NOT NULL,
 body TEXT NOT NULL,
 recipient_name TEXT NOT NULL,
 from_name TEXT NOT NULL,
 reply_to TEXT NOT NULL,
 reply_to_name TEXT NOT NULL,
 sender TEXT NOT NULL,
 message_id TEXT NOT NULL,
 html TEXT NOT NULL,
 attachments TEXT CHECK (json_type(attachments)='array'),
 to_addresses TEXT CHECK (json_type(to_addresses)='array'),
 cc_addresses TEXT CHECK (json_type(cc_addresses)='array'),
 bcc_addresses TEXT CHECK (json_type(bcc_addresses)='array'),
 in_reply_to TEXT NOT NULL,
 reference_ids TEXT CHECK (json_type(reference_ids)='array'),
 auto_reply INTEGER NOT NULL CHECK (auto_reply IN (0,1)),
 delivered_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec')*1000000 AS INTEGER))
) STRICT;

---- create above / drop below ----

CREATE TEMP TABLE grail_jobs_delivery_guard (empty INTEGER CHECK (empty = 1));
INSERT INTO grail_jobs_delivery_guard SELECT NOT EXISTS (SELECT 1 FROM grail_jobs_deliveries);
DROP TABLE grail_jobs_delivery_guard;
DROP TABLE grail_jobs_deliveries;
