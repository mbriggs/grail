CREATE TABLE products (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL CHECK (trim(name) <> ''),
    inventory_count INTEGER NOT NULL CHECK (inventory_count BETWEEN 0 AND 2147483647),
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    lock_version INTEGER NOT NULL DEFAULT 0 CHECK (lock_version >= 0)
, category_id INTEGER REFERENCES categories ON DELETE SET NULL, gallery TEXT NOT NULL DEFAULT '')
;
CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY)
;
CREATE TABLE grail_metadata(key TEXT PRIMARY KEY NOT NULL,value TEXT NOT NULL)
;
CREATE TABLE categories (
    id INTEGER PRIMARY KEY,
    parent_id INTEGER REFERENCES categories ON DELETE SET NULL,
    name TEXT NOT NULL UNIQUE
) STRICT
;
CREATE TABLE warehouses (
    region TEXT COLLATE NOCASE NOT NULL,
    code TEXT NOT NULL,
    PRIMARY KEY(region, code)
) STRICT, WITHOUT ROWID
;
CREATE TABLE placements (
    id INTEGER PRIMARY KEY,
    product_id INTEGER NOT NULL REFERENCES products ON DELETE CASCADE,
    region TEXT COLLATE NOCASE NOT NULL,
    warehouse_code TEXT NOT NULL,
    aisle TEXT NOT NULL,
    FOREIGN KEY(region, warehouse_code) REFERENCES warehouses ON DELETE CASCADE
) STRICT
;
CREATE TABLE grail_cable_topics (
    topic TEXT PRIMARY KEY,
    position INTEGER NOT NULL
) STRICT, WITHOUT ROWID
;
CREATE TABLE grail_cable_messages (
    topic TEXT NOT NULL,
    position INTEGER NOT NULL,
    payload BLOB NOT NULL,
    created_at REAL NOT NULL DEFAULT (unixepoch('subsec')),
    PRIMARY KEY (topic, position)
) STRICT, WITHOUT ROWID
;
CREATE TABLE grail_jobs_pending (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 queue TEXT NOT NULL,
 payload BLOB NOT NULL,
 available_at INTEGER NOT NULL DEFAULT 0,
 attempts INTEGER NOT NULL DEFAULT 0,
 failed_at INTEGER,
 failures INTEGER NOT NULL DEFAULT 0,
 last_error TEXT,
 token TEXT
, readmitted INTEGER NOT NULL DEFAULT 0, priority INTEGER NOT NULL DEFAULT 0
 CHECK(priority BETWEEN -2147483648 AND 2147483647), key_digest BLOB, capacity INTEGER, duration_ms INTEGER, discard_conflict INTEGER, reserved_until INTEGER, admission TEXT NOT NULL DEFAULT 'ready'
 CHECK (admission IN ('ready','scheduled','blocked','admit')), retry_counts TEXT
 CHECK (retry_counts IS NULL OR json_type(retry_counts)='object'), batch_id INTEGER REFERENCES grail_jobs_batches(id), continuation BLOB
 CHECK (continuation IS NULL OR json_type(CAST(continuation AS TEXT))='object'), enqueued_at INTEGER, scheduled_at INTEGER, environment BLOB
 CHECK (environment IS NULL OR json_type(CAST(environment AS TEXT))='object'), task_id INTEGER, start_by INTEGER, claimed_at INTEGER, started_at INTEGER, lost_turn INTEGER NOT NULL DEFAULT 0) STRICT
;
CREATE TABLE product_photos (
    product_id INTEGER PRIMARY KEY REFERENCES products ON DELETE CASCADE,
    blob_key TEXT NOT NULL,
    access_token TEXT NOT NULL UNIQUE
, filename TEXT NOT NULL DEFAULT 'photo', caption TEXT NOT NULL DEFAULT '') STRICT, WITHOUT ROWID
;
CREATE TABLE grail_jobs_pauses (
 queue TEXT PRIMARY KEY
) STRICT, WITHOUT ROWID
;
CREATE TABLE grail_jobs_clears (
 singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
 generation INTEGER NOT NULL
) STRICT
;
CREATE TABLE grail_jobs_recurring_tasks (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 task_key TEXT NOT NULL UNIQUE,
 dynamic INTEGER NOT NULL CHECK (dynamic IN (0,1)),
 schedule TEXT NOT NULL,
 next_at INTEGER NOT NULL,
 queue TEXT NOT NULL,
 payload BLOB NOT NULL,
 priority INTEGER NOT NULL,
 key_digest BLOB,
 capacity INTEGER,
 duration_ms INTEGER,
 discard_conflict INTEGER
, registered_at INTEGER, start_within_ms INTEGER) STRICT
;
CREATE TABLE grail_jobs_recurring_executions (
 task_key TEXT NOT NULL,
 run_at INTEGER NOT NULL,
 job_id INTEGER NOT NULL,
 PRIMARY KEY(task_key,run_at)
) STRICT, WITHOUT ROWID
;
CREATE TABLE grail_jobs_batches (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 description TEXT NOT NULL,
 metadata BLOB NOT NULL,
 callbacks BLOB NOT NULL,
 total INTEGER NOT NULL DEFAULT 0,
 pending INTEGER NOT NULL DEFAULT 0 CHECK (pending>=0),
 failed INTEGER NOT NULL DEFAULT 0 CHECK (pending+failed<=total),
 started_at INTEGER,
 finished_at INTEGER,
 retry_at INTEGER NOT NULL DEFAULT 0,
 callback_error TEXT NOT NULL DEFAULT ''
, environment BLOB
 CHECK (environment IS NULL OR json_type(CAST(environment AS TEXT))='object')) STRICT
;
CREATE TABLE grail_jobs_processes (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 supervisor TEXT NOT NULL,
 name TEXT NOT NULL,
 kind TEXT NOT NULL,
 hostname TEXT NOT NULL,
 pid INTEGER NOT NULL,
 concurrency INTEGER NOT NULL CHECK (concurrency > 0),
 active INTEGER NOT NULL DEFAULT 0 CHECK (active >= 0),
 started_at INTEGER NOT NULL,
 heartbeat_at INTEGER NOT NULL,
 expires_at INTEGER NOT NULL
, dispatcher TEXT
 CHECK (dispatcher IS NULL OR (kind='dispatcher' AND json_valid(dispatcher)))) STRICT
;
CREATE TABLE original_uploads (
    blob_key TEXT PRIMARY KEY,
    reserved_at INTEGER NOT NULL DEFAULT (unixepoch())
, preview BLOB) STRICT, WITHOUT ROWID
;
CREATE TABLE gallery_photos (
    access_token TEXT PRIMARY KEY,
    product_id INTEGER NOT NULL REFERENCES products ON DELETE CASCADE,
    blob_key TEXT NOT NULL UNIQUE,
    filename TEXT NOT NULL
, preview BLOB) STRICT, WITHOUT ROWID
;
CREATE TABLE packs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    product_id INTEGER NOT NULL REFERENCES products ON DELETE CASCADE,
    label TEXT NOT NULL CHECK (trim(label) <> ''),
    units INTEGER NOT NULL CHECK (units BETWEEN 1 AND 2147483647)
) STRICT
;
CREATE TABLE barcodes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    pack_id INTEGER NOT NULL REFERENCES packs ON DELETE CASCADE,
    code TEXT NOT NULL CHECK (length(code) BETWEEN 1 AND 32 AND code NOT GLOB '*[^0-9]*')
) STRICT
;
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
, headers TEXT CHECK (json_type(headers)='array')) STRICT
;
CREATE TABLE grail_jobs_task_successes (
 task_id INTEGER PRIMARY KEY,
 succeeded_at INTEGER NOT NULL
) STRICT
;
CREATE TABLE grail_jobs_effects (
 key TEXT PRIMARY KEY,
 attempt TEXT NOT NULL,
 queue TEXT NOT NULL,
 job_id INTEGER,
 started_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
 finished_at INTEGER
) STRICT, WITHOUT ROWID
;
CREATE TABLE grail_jobs_rates (
    name TEXT PRIMARY KEY,
    full_us INTEGER NOT NULL, -- When nothing taken counts any more.
    retry_us INTEGER NOT NULL, -- The time given to the last refused job.
    wait_us INTEGER NOT NULL -- The answer to the last caller: 0 to go on, -1 to ask again.
) STRICT, WITHOUT ROWID
;
CREATE INDEX products_by_category ON products(category_id)
;
CREATE UNIQUE INDEX product_at_warehouse ON placements(product_id, region, warehouse_code)
;
CREATE INDEX placements_by_warehouse ON placements(region, warehouse_code)
;
CREATE INDEX grail_cable_expiry ON grail_cable_messages(created_at)
;
CREATE INDEX grail_jobs_oldest ON grail_jobs_pending(queue, id) WHERE failed_at IS NULL
;
CREATE INDEX photos_by_blob ON product_photos(blob_key)
;
CREATE INDEX grail_jobs_keys ON grail_jobs_pending(key_digest,capacity) WHERE key_digest IS NOT NULL
;
CREATE INDEX grail_jobs_holders ON grail_jobs_pending(key_digest,reserved_until)
 WHERE reserved_until IS NOT NULL
;
CREATE INDEX grail_jobs_waiters ON grail_jobs_pending(key_digest,priority,id) WHERE admission='blocked'
;
CREATE INDEX grail_jobs_schedules ON grail_jobs_pending(available_at,priority,id) WHERE admission='scheduled'
;
CREATE INDEX grail_jobs_expiry ON grail_jobs_pending(CASE WHEN token IS NULL THEN reserved_until ELSE available_at END)
 WHERE reserved_until IS NOT NULL
;
CREATE INDEX grail_jobs_priority ON grail_jobs_pending(queue,priority,id,available_at)
 WHERE failed_at IS NULL AND admission='ready'
;
CREATE INDEX grail_jobs_ready ON grail_jobs_pending(queue,available_at,priority,id)
 WHERE failed_at IS NULL AND admission='ready'
;
CREATE INDEX grail_jobs_recurring_due ON grail_jobs_recurring_tasks(next_at)
;
CREATE INDEX grail_jobs_recurring_age ON grail_jobs_recurring_executions(run_at)
;
CREATE INDEX grail_jobs_drained ON grail_jobs_batches(retry_at,id)
 WHERE started_at IS NOT NULL AND finished_at IS NULL AND pending=0
;
CREATE INDEX grail_jobs_finished ON grail_jobs_batches(finished_at) WHERE failed=0 AND finished_at IS NOT NULL
;
CREATE INDEX grail_jobs_members ON grail_jobs_pending(batch_id) WHERE batch_id IS NOT NULL
;
CREATE INDEX grail_jobs_expiring_processes ON grail_jobs_processes(expires_at)
;
CREATE INDEX gallery_by_product ON gallery_photos(product_id)
;
CREATE INDEX packs_by_product ON packs(product_id)
;
CREATE INDEX barcodes_by_pack ON barcodes(pack_id)
;
CREATE INDEX grail_jobs_task ON grail_jobs_pending(task_id) WHERE task_id IS NOT NULL
;
CREATE INDEX grail_jobs_effects_open ON grail_jobs_effects(started_at,key) WHERE finished_at IS NULL
;
CREATE INDEX grail_jobs_effects_job ON grail_jobs_effects(job_id) WHERE finished_at IS NULL
;
CREATE INDEX grail_jobs_lost_turns ON grail_jobs_pending(key_digest) WHERE lost_turn=1
;
CREATE TRIGGER grail_cable_advance AFTER INSERT ON grail_cable_messages
BEGIN
    INSERT INTO grail_cable_topics(topic,position) VALUES(NEW.topic,NEW.position)
    ON CONFLICT(topic) DO UPDATE SET position=excluded.position;
END
;
CREATE TRIGGER grail_jobs_readmit AFTER UPDATE OF token, failed_at ON grail_jobs_pending
 WHEN (old.token IS NOT NULL OR old.failed_at IS NOT NULL)
 AND new.token IS NULL AND new.failed_at IS NULL
 BEGIN
  UPDATE grail_jobs_pending SET readmitted=coalesce(
    (SELECT generation FROM grail_jobs_clears WHERE singleton=1),0)
  WHERE id=new.id;
 END
;
CREATE TRIGGER grail_jobs_join_batch BEFORE INSERT ON grail_jobs_pending
 WHEN new.batch_id IS NOT NULL
 BEGIN
  UPDATE grail_jobs_batches SET total=total+1,pending=pending+1
   WHERE id=new.batch_id AND finished_at IS NULL;
  SELECT RAISE(ABORT,'batch already finished') WHERE changes()=0;
 END
;
CREATE TRIGGER grail_jobs_complete_member AFTER DELETE ON grail_jobs_pending
 WHEN old.batch_id IS NOT NULL
 BEGIN
  UPDATE grail_jobs_batches SET pending=pending-1 WHERE id=old.batch_id;
 END
;
CREATE TRIGGER grail_jobs_fail_member AFTER UPDATE OF failed_at ON grail_jobs_pending
 WHEN old.batch_id IS NOT NULL AND new.failed_at IS NOT NULL
 BEGIN
  UPDATE grail_jobs_batches SET pending=pending-1,failed=failed+1 WHERE id=old.batch_id;
  UPDATE grail_jobs_pending SET batch_id=NULL WHERE id=new.id;
 END
;
CREATE TRIGGER grail_jobs_submit AFTER INSERT ON grail_jobs_pending
 BEGIN
  UPDATE grail_jobs_pending SET enqueued_at=CAST(unixepoch('subsec')*1000 AS INTEGER),
   scheduled_at=new.available_at WHERE id=new.id;
 END
;
CREATE TRIGGER grail_jobs_resubmit AFTER UPDATE OF retry_counts ON grail_jobs_pending
 WHEN old.token IS NOT NULL AND new.token IS NULL AND new.failed_at IS NULL
 BEGIN
  UPDATE grail_jobs_pending SET enqueued_at=CAST(unixepoch('subsec')*1000 AS INTEGER),
   scheduled_at=new.available_at WHERE id=new.id;
 END
;
CREATE TRIGGER grail_jobs_forget_successes AFTER DELETE ON grail_jobs_recurring_tasks
 BEGIN
  DELETE FROM grail_jobs_task_successes WHERE task_id=old.id;
 END
;
CREATE TRIGGER grail_jobs_register_task AFTER INSERT ON grail_jobs_recurring_tasks
 BEGIN
  UPDATE grail_jobs_recurring_tasks SET registered_at=CAST(unixepoch('subsec') * 1000 AS INTEGER) WHERE id=new.id;
 END
;
CREATE TRIGGER grail_jobs_register AFTER INSERT ON grail_jobs_pending
 WHEN new.key_digest IS NOT NULL
 BEGIN
  -- Only a job that is sure to start after this transaction can stand for the new one.
  -- A clear that began earlier must leave that job, which is now newer work.
  -- The plus signs make SQLite look the key up instead of walking the queue.
  -- Go refuses a time or a start limit here, but a hook can add one to a recurring task.
  -- Then keep the job.
  UPDATE grail_jobs_pending SET readmitted=coalesce((SELECT generation FROM grail_jobs_clears),0)
   WHERE new.discard_conflict=2 AND new.start_by IS NULL
    AND new.available_at<=CAST(unixepoch('subsec')*1000 AS INTEGER)
    AND id=(SELECT id FROM grail_jobs_pending WHERE key_digest=new.key_digest AND id<>new.id
     AND +queue=new.queue AND +admission IN ('ready','blocked') AND token IS NULL AND claimed_at IS NULL
     AND failed_at IS NULL AND start_by IS NULL
     AND available_at<=CAST(unixepoch('subsec')*1000 AS INTEGER) LIMIT 1);
  DELETE FROM grail_jobs_pending WHERE changes()=1 AND id=new.id;
  -- Siblings share one capacity. Probe one indexed row and skip the
  -- group update entirely when the incoming limit has not changed.
  UPDATE grail_jobs_pending SET capacity=new.capacity
   WHERE key_digest=CASE WHEN new.capacity<>(
    SELECT capacity FROM grail_jobs_pending WHERE key_digest=new.key_digest AND id<>new.id LIMIT 1
   ) THEN new.key_digest END AND id<>new.id;
  UPDATE grail_jobs_pending SET admission=CASE WHEN new.available_at<=CAST(unixepoch('subsec')*1000 AS INTEGER)
   THEN 'admit' ELSE 'scheduled' END WHERE id=new.id;
 END
;
CREATE TRIGGER grail_jobs_mark_claimed AFTER UPDATE OF token ON grail_jobs_pending
 WHEN new.token IS NOT NULL AND new.token IS NOT old.token
 BEGIN
  UPDATE grail_jobs_pending SET started_at=CAST(unixepoch('subsec')*1000 AS INTEGER),
   claimed_at=coalesce(claimed_at,CAST(unixepoch('subsec')*1000 AS INTEGER)),
   discard_conflict=CASE WHEN old.claimed_at IS NOT NULL THEN discard_conflict
    WHEN key_digest IS NOT NULL THEN 0 END WHERE id=new.id;
 END
;
CREATE TRIGGER grail_jobs_admit AFTER UPDATE OF admission ON grail_jobs_pending
 WHEN new.admission='admit'
 BEGIN
  -- On an increase, the new arrival and older blocked jobs compete for
  -- every available reservation in priority order. Keep the arrival's
  -- scheduled time and stamp previously blocked jobs at promotion.
  UPDATE grail_jobs_pending SET admission='ready',
   available_at=CASE WHEN id=new.id THEN available_at ELSE CAST(unixepoch('subsec')*1000 AS INTEGER) END,
   reserved_until=CAST(unixepoch('subsec')*1000 AS INTEGER)+duration_ms,lost_turn=0,
   readmitted=coalesce((SELECT generation FROM grail_jobs_clears),0)
   WHERE id IN (SELECT id FROM (
    SELECT id,priority FROM grail_jobs_pending WHERE key_digest=new.key_digest AND admission='blocked'
    UNION ALL SELECT new.id,new.priority
    ORDER BY priority,id LIMIT max(0,new.capacity-(SELECT count(*) FROM grail_jobs_pending
     WHERE key_digest=new.key_digest AND reserved_until IS NOT NULL))));
  UPDATE grail_jobs_pending SET admission='blocked' WHERE id=new.id AND admission='admit';
  UPDATE grail_jobs_pending SET admission='blocked',token=NULL,reserved_until=NULL
   WHERE id=(SELECT id FROM grail_jobs_pending WHERE key_digest=new.key_digest AND reserved_until IS NOT NULL
    AND CASE WHEN token IS NULL THEN reserved_until ELSE available_at END<=CAST(unixepoch('subsec')*1000 AS INTEGER)
    ORDER BY reserved_until LIMIT 1)
   AND EXISTS(SELECT 1 FROM grail_jobs_pending WHERE id=new.id AND admission='blocked');
  DELETE FROM grail_jobs_pending WHERE id=new.id AND admission='blocked' AND discard_conflict=1;
 END
;
CREATE TRIGGER grail_jobs_release AFTER UPDATE OF reserved_until ON grail_jobs_pending
 WHEN old.reserved_until IS NOT NULL AND new.reserved_until IS NULL
 BEGIN
  -- A claim means that workers were here, so what waited before that is over.
  UPDATE grail_jobs_pending SET lost_turn=0
   WHERE key_digest=CASE WHEN old.token IS NOT NULL THEN old.key_digest END AND lost_turn=1;
  UPDATE grail_jobs_pending SET lost_turn=1 WHERE id=new.id AND new.admission='blocked';
  UPDATE grail_jobs_pending SET admission='ready',
   available_at=CASE WHEN lost_turn=1 THEN min(available_at,CAST(unixepoch('subsec')*1000 AS INTEGER))
    ELSE CAST(unixepoch('subsec')*1000 AS INTEGER) END,
   reserved_until=CAST(unixepoch('subsec')*1000 AS INTEGER)+duration_ms,lost_turn=0,
   readmitted=coalesce((SELECT generation FROM grail_jobs_clears),0)
   WHERE id=(SELECT id FROM grail_jobs_pending WHERE key_digest=old.key_digest AND admission='blocked'
    AND id<>old.id ORDER BY priority,id LIMIT 1)
   AND (SELECT count(*) FROM grail_jobs_pending WHERE key_digest=old.key_digest
    AND reserved_until IS NOT NULL)<old.capacity;
 END
;
CREATE TRIGGER grail_jobs_finish AFTER DELETE ON grail_jobs_pending
 WHEN old.reserved_until IS NOT NULL
  AND (SELECT count(*) FROM grail_jobs_pending WHERE key_digest=old.key_digest
       AND reserved_until IS NOT NULL)<old.capacity
 BEGIN
  UPDATE grail_jobs_pending SET lost_turn=0 WHERE key_digest=old.key_digest AND lost_turn=1;
  UPDATE grail_jobs_pending SET admission='ready',available_at=CAST(unixepoch('subsec')*1000 AS INTEGER),
   reserved_until=CAST(unixepoch('subsec')*1000 AS INTEGER)+duration_ms,lost_turn=0,
   readmitted=coalesce((SELECT generation FROM grail_jobs_clears),0)
   WHERE id=(SELECT id FROM grail_jobs_pending WHERE key_digest=old.key_digest AND admission='blocked'
    ORDER BY priority,id LIMIT 1);
 END
;
INSERT INTO schema_migrations(version) VALUES (1);
INSERT INTO schema_migrations(version) VALUES (2);
INSERT INTO schema_migrations(version) VALUES (20261213052433);
INSERT INTO schema_migrations(version) VALUES (20261215134542);
INSERT INTO schema_migrations(version) VALUES (20261215150000);
INSERT INTO schema_migrations(version) VALUES (20261215232014);
INSERT INTO schema_migrations(version) VALUES (20261215232507);
INSERT INTO schema_migrations(version) VALUES (20261215232925);
INSERT INTO schema_migrations(version) VALUES (20261215234258);
INSERT INTO schema_migrations(version) VALUES (20261215235231);
INSERT INTO schema_migrations(version) VALUES (20261215235835);
INSERT INTO schema_migrations(version) VALUES (20261216000621);
INSERT INTO schema_migrations(version) VALUES (20261216001752);
INSERT INTO schema_migrations(version) VALUES (20261216003000);
INSERT INTO schema_migrations(version) VALUES (20261216004000);
INSERT INTO schema_migrations(version) VALUES (20261216021711);
INSERT INTO schema_migrations(version) VALUES (20261216022434);
INSERT INTO schema_migrations(version) VALUES (20261216030000);
INSERT INTO schema_migrations(version) VALUES (20261216031000);
INSERT INTO schema_migrations(version) VALUES (20261216053000);
INSERT INTO schema_migrations(version) VALUES (20261216060000);
INSERT INTO schema_migrations(version) VALUES (20261216070000);
INSERT INTO schema_migrations(version) VALUES (20261216080000);
INSERT INTO schema_migrations(version) VALUES (20261216090000);
INSERT INTO schema_migrations(version) VALUES (20261216104000);
INSERT INTO schema_migrations(version) VALUES (20261219000000);
INSERT INTO schema_migrations(version) VALUES (20261220000000);
INSERT INTO schema_migrations(version) VALUES (20261220010000);
INSERT INTO schema_migrations(version) VALUES (20261220150000);
INSERT INTO schema_migrations(version) VALUES (20261227003000);
INSERT INTO schema_migrations(version) VALUES (20261227020000);
INSERT INTO schema_migrations(version) VALUES (20261228043237);
INSERT INTO schema_migrations(version) VALUES (20261228071019);
INSERT INTO schema_migrations(version) VALUES (20261228104640);
INSERT INTO schema_migrations(version) VALUES (20261228120813);
INSERT INTO schema_migrations(version) VALUES (20261229145113);
INSERT INTO schema_migrations(version) VALUES (20261229203640);
