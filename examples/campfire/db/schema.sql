CREATE TABLE users (
    name TEXT NOT NULL DEFAULT '',
    role TEXT NOT NULL DEFAULT 'member' CHECK (role IN ('member', 'administrator', 'bot')),
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    email_address text UNIQUE,
    password_digest text NOT NULL
, status TEXT NOT NULL DEFAULT 'active'
    CHECK(status IN ('active','deactivated','banned')), bio TEXT NOT NULL DEFAULT '')
;
CREATE TABLE sessions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_digest text NOT NULL UNIQUE,
    expires_at INTEGER NOT NULL
, ip_address TEXT NOT NULL DEFAULT '', last_active_at INTEGER NOT NULL DEFAULT 0, user_agent TEXT NOT NULL DEFAULT '')
;
CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY)
;
CREATE TABLE grail_metadata(key TEXT PRIMARY KEY NOT NULL,value TEXT NOT NULL)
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
CREATE TABLE accounts (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    name TEXT NOT NULL
, verify_email_addresses BOOLEAN NOT NULL DEFAULT FALSE, restrict_room_creation BOOLEAN NOT NULL DEFAULT FALSE, restrict_custom_emoji_to_administrators BOOLEAN NOT NULL DEFAULT FALSE, voice_notes_enabled BOOLEAN NOT NULL DEFAULT TRUE)
;
CREATE TABLE rooms (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL,
    type TEXT NOT NULL,
    creator_id INTEGER NOT NULL REFERENCES users(id)
, updated_at INTEGER NOT NULL DEFAULT 0, messages_count INTEGER NOT NULL DEFAULT 0 CHECK(messages_count >= 0))
;
CREATE TABLE avatars (
    user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    data BLOB NOT NULL
, version INTEGER NOT NULL DEFAULT 0)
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
CREATE TABLE messages (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    room_id INTEGER NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
    creator_id INTEGER NOT NULL REFERENCES users(id),
    body TEXT NOT NULL,
    client_message_id TEXT NOT NULL,
    created_at INTEGER NOT NULL
)
;
CREATE TABLE invitations (
    account_id INTEGER PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    code TEXT NOT NULL UNIQUE
)
;
CREATE TABLE mention_keys (
    account_id INTEGER PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    secret BLOB NOT NULL CHECK (length(secret) = 32)
)
;
CREATE TABLE bans (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    ip_address TEXT NOT NULL,
    PRIMARY KEY (user_id, ip_address)
)
;
CREATE TABLE logos (
    account_id INTEGER PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    version TEXT NOT NULL,
    large BLOB NOT NULL,
    small BLOB NOT NULL
)
;
CREATE TABLE custom_emojis (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    creator_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
    name TEXT NOT NULL UNIQUE,
    image BLOB NOT NULL,
    content_type TEXT NOT NULL CHECK(content_type IN ('image/png','image/gif','image/webp'))
)
;
CREATE TABLE boosts (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    booster_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    content TEXT NOT NULL CHECK(length(content) BETWEEN 1 AND 16),
    created_at INTEGER NOT NULL
)
;
CREATE TABLE visits (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    room_id INTEGER NOT NULL,
    user_id INTEGER NOT NULL,
    session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    present_until INTEGER, retire_at INTEGER NOT NULL DEFAULT 0,
    FOREIGN KEY (room_id, user_id) REFERENCES memberships(room_id, user_id) ON DELETE CASCADE
)
;
CREATE TABLE push_subscriptions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    endpoint TEXT NOT NULL,
    p256dh_key TEXT NOT NULL,
    auth_key TEXT NOT NULL,
    user_agent TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE(user_id, endpoint, p256dh_key, auth_key)
)
;
CREATE TABLE message_file_parts (
    message_id INTEGER NOT NULL REFERENCES message_files(message_id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    data BLOB NOT NULL CHECK (length(data) BETWEEN 1 AND 1048576),
    PRIMARY KEY (message_id, position)
) WITHOUT ROWID
;
CREATE TABLE message_video_parts (
    message_id INTEGER NOT NULL REFERENCES message_files(message_id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    data BLOB NOT NULL CHECK (length(data) BETWEEN 1 AND 1048576),
    PRIMARY KEY (message_id, position)
) WITHOUT ROWID
;
CREATE TABLE "message_files" (
    message_id INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
    filename TEXT NOT NULL,
    preview BLOB,
    media_type TEXT NOT NULL DEFAULT '',
    byte_size INTEGER NOT NULL DEFAULT 0 CHECK (byte_size >= 0),
    playable_size INTEGER CHECK (playable_size > 0),
    file_id TEXT NOT NULL UNIQUE DEFAULT (lower(hex(randomblob(16))))
        CHECK (length(file_id) = 32 AND file_id NOT GLOB '*[^0-9a-f]*')
, duration REAL CHECK (duration > 0), preview_width INTEGER NOT NULL DEFAULT 0, preview_height INTEGER NOT NULL DEFAULT 0)
;
CREATE TABLE searches (
    id INTEGER PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    query TEXT NOT NULL,
    UNIQUE(user_id, query)
)
;
CREATE VIRTUAL TABLE message_search_index USING fts5(body, tokenize=porter)
;
CREATE TABLE bot_credentials (
    user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    token TEXT NOT NULL CHECK (length(token) > 0),
    webhook_url TEXT NOT NULL DEFAULT ''
)
;
CREATE TABLE webhook_deliveries (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    room_id INTEGER NOT NULL,
    bot_id INTEGER NOT NULL REFERENCES bot_credentials(user_id) ON DELETE CASCADE,
    FOREIGN KEY (room_id,bot_id) REFERENCES memberships(room_id,user_id) ON DELETE CASCADE,
    UNIQUE (message_id,bot_id)
)
;
CREATE TABLE custom_styles (
    account_id INTEGER PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    version TEXT NOT NULL,
    css TEXT NOT NULL
)
;
CREATE TABLE import_origins (
    key TEXT PRIMARY KEY NOT NULL,
    user_id INTEGER REFERENCES users(id) ON DELETE CASCADE,
    room_id INTEGER REFERENCES rooms(id) ON DELETE CASCADE,
    message_id INTEGER REFERENCES messages(id) ON DELETE CASCADE,
    CHECK ((user_id IS NOT NULL) + (room_id IS NOT NULL) + (message_id IS NOT NULL) = 1)
)
;
CREATE TABLE import_runs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    creator_id INTEGER NOT NULL REFERENCES users(id),
    byte_size INTEGER NOT NULL CHECK(byte_size >= 0),
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK(status IN ('pending','processing','completed','failed')),
    source TEXT NOT NULL DEFAULT '',
    failure TEXT NOT NULL DEFAULT '',
    rooms_total INTEGER NOT NULL DEFAULT 0,
    rooms_imported INTEGER NOT NULL DEFAULT 0,
    attempt INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL, job_id INTEGER NOT NULL DEFAULT 0,
    CHECK((status='failed') = (failure<>'') AND rooms_imported BETWEEN 0 AND rooms_total)
)
;
CREATE TABLE import_parts (
    import_run_id INTEGER NOT NULL REFERENCES import_runs(id) ON DELETE CASCADE,
    position INTEGER NOT NULL,
    data BLOB NOT NULL,
    PRIMARY KEY(import_run_id,position)
) WITHOUT ROWID
;
CREATE TABLE "memberships" (
    room_id INTEGER NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    involvement TEXT NOT NULL DEFAULT 'mentions',
    unread_at INTEGER,
    access_id TEXT NOT NULL DEFAULT (lower(hex(randomblob(16)))),
    PRIMARY KEY (room_id, user_id)
)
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
CREATE INDEX sessions_user ON sessions(user_id)
;
CREATE INDEX grail_jobs_oldest ON grail_jobs_pending(queue, id) WHERE failed_at IS NULL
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
CREATE INDEX grail_cable_expiry ON grail_cable_messages(created_at)
;
CREATE INDEX messages_room ON messages(room_id, created_at, id)
;
CREATE INDEX bans_address ON bans(ip_address)
;
CREATE INDEX messages_by_creator ON messages(creator_id, id)
;
CREATE INDEX boosts_message ON boosts(message_id, created_at, id)
;
CREATE INDEX boosts_booster ON boosts(booster_id)
;
CREATE INDEX visits_membership ON visits(room_id, user_id, present_until)
;
CREATE INDEX visits_session ON visits(session_id)
;
CREATE INDEX recent_searches ON searches(user_id, id DESC)
;
CREATE INDEX webhook_bot ON webhook_deliveries(bot_id,room_id)
;
CREATE INDEX imported_users ON import_origins(user_id)
;
CREATE INDEX imported_rooms ON import_origins(room_id)
;
CREATE INDEX imported_messages ON import_origins(message_id)
;
CREATE INDEX active_imports ON import_runs(status,updated_at)
;
CREATE INDEX memberships_user ON memberships(user_id, room_id)
;
CREATE INDEX visits_retirement ON visits(retire_at)
;
CREATE INDEX grail_jobs_task ON grail_jobs_pending(task_id) WHERE task_id IS NOT NULL
;
CREATE INDEX grail_jobs_effects_open ON grail_jobs_effects(started_at,key) WHERE finished_at IS NULL
;
CREATE INDEX grail_jobs_effects_job ON grail_jobs_effects(job_id) WHERE finished_at IS NULL
;
CREATE INDEX grail_jobs_lost_turns ON grail_jobs_pending(key_digest) WHERE lost_turn=1
;
CREATE INDEX push_subscriptions_endpoint ON push_subscriptions(endpoint)
;
CREATE VIEW room_presences AS
SELECT v.room_id, v.user_id, v.present_until, s.expires_at
FROM visits v JOIN sessions s ON s.id = v.session_id AND s.user_id = v.user_id
WHERE v.present_until IS NOT NULL
;
CREATE VIEW shared_rooms AS
SELECT id, name FROM rooms WHERE type <> 'Rooms::Direct'
;
CREATE VIEW active_push_devices AS
SELECT p.id, p.user_id, p.endpoint, p.p256dh_key, p.auth_key, p.updated_at
FROM push_subscriptions p JOIN users u ON u.id = p.user_id
WHERE u.status = 'active'
;
CREATE VIEW chat_directory AS
SELECT u.id, u.name, a.version AS avatar_version, u.bio
FROM users u LEFT JOIN avatars a ON a.user_id = u.id
WHERE u.status = 'active'
;
CREATE VIEW message_cards AS
SELECT m.id, m.room_id, m.body, m.client_message_id AS client_id, u.name AS author, u.bio AS author_bio, m.creator_id,
 coalesce(f.filename, '') AS filename, coalesce(f.media_type, '') AS media_type, f.preview IS NOT NULL AS has_preview,
 coalesce(f.preview_width, 0) AS preview_width, coalesce(f.preview_height, 0) AS preview_height,
 f.playable_size IS NOT NULL AS has_playback, coalesce(f.duration, 0) AS duration, coalesce(f.file_id, '') AS file_id,
 m.created_at, (SELECT secret FROM mention_keys WHERE account_id = 1) AS secret,
 (SELECT version FROM avatars WHERE user_id = u.id) AS version
FROM messages m LEFT JOIN message_files f ON f.message_id = m.id JOIN users u ON u.id = m.creator_id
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
CREATE TRIGGER grail_cable_advance AFTER INSERT ON grail_cable_messages
BEGIN
    INSERT INTO grail_cable_topics(topic,position) VALUES(NEW.topic,NEW.position)
    ON CONFLICT(topic) DO UPDATE SET position=excluded.position;
END
;
CREATE TRIGGER trim_recent_searches AFTER INSERT ON searches
BEGIN
    DELETE FROM searches WHERE user_id = NEW.user_id AND id < (
        SELECT id FROM searches WHERE user_id = NEW.user_id
        ORDER BY id DESC LIMIT 1 OFFSET 9
    );
END
;
CREATE TRIGGER forget_message AFTER DELETE ON messages
BEGIN
    DELETE FROM message_search_index WHERE rowid = OLD.id;
END
;
CREATE TRIGGER rename_indexed_file AFTER UPDATE OF filename ON message_files
WHEN (SELECT body FROM messages WHERE id = NEW.message_id) = ''
BEGIN
    UPDATE message_search_index SET body = NEW.filename WHERE rowid = NEW.message_id;
END
;
CREATE TRIGGER count_message AFTER INSERT ON messages
BEGIN
    UPDATE rooms SET messages_count = messages_count + 1 WHERE id = NEW.room_id;
END
;
CREATE TRIGGER uncount_message AFTER DELETE ON messages
BEGIN
    UPDATE rooms SET messages_count = messages_count - 1 WHERE id = OLD.room_id;
END
;
CREATE TRIGGER move_message AFTER UPDATE OF room_id ON messages
WHEN OLD.room_id <> NEW.room_id
BEGIN
    UPDATE rooms SET messages_count = messages_count - 1 WHERE id = OLD.room_id;
    UPDATE rooms SET messages_count = messages_count + 1 WHERE id = NEW.room_id;
END
;
CREATE TRIGGER cancel_bot_deliveries AFTER UPDATE OF token,webhook_url ON bot_credentials
WHEN OLD.token <> NEW.token OR OLD.webhook_url <> NEW.webhook_url
BEGIN
    DELETE FROM webhook_deliveries WHERE bot_id=OLD.user_id;
END
;
CREATE TRIGGER cancel_edited_deliveries AFTER UPDATE OF body,room_id ON messages
WHEN OLD.body <> NEW.body OR OLD.room_id <> NEW.room_id
BEGIN
    DELETE FROM webhook_deliveries WHERE message_id=OLD.id;
END
;
CREATE TRIGGER cancel_file_deliveries AFTER DELETE ON message_files
BEGIN
    DELETE FROM webhook_deliveries WHERE message_id=OLD.message_id;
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
INSERT INTO schema_migrations(version) VALUES (20261216161404);
INSERT INTO schema_migrations(version) VALUES (20261216161432);
INSERT INTO schema_migrations(version) VALUES (20261216161433);
INSERT INTO schema_migrations(version) VALUES (20261216161434);
INSERT INTO schema_migrations(version) VALUES (20261216161435);
INSERT INTO schema_migrations(version) VALUES (20261216161436);
INSERT INTO schema_migrations(version) VALUES (20261216161437);
INSERT INTO schema_migrations(version) VALUES (20261216161438);
INSERT INTO schema_migrations(version) VALUES (20261216161439);
INSERT INTO schema_migrations(version) VALUES (20261216161440);
INSERT INTO schema_migrations(version) VALUES (20261216161441);
INSERT INTO schema_migrations(version) VALUES (20261216161442);
INSERT INTO schema_migrations(version) VALUES (20261216161443);
INSERT INTO schema_migrations(version) VALUES (20261216161444);
INSERT INTO schema_migrations(version) VALUES (20261216161445);
INSERT INTO schema_migrations(version) VALUES (20261216161500);
INSERT INTO schema_migrations(version) VALUES (20261216161905);
INSERT INTO schema_migrations(version) VALUES (20261216170000);
INSERT INTO schema_migrations(version) VALUES (20261216170100);
INSERT INTO schema_migrations(version) VALUES (20261216170200);
INSERT INTO schema_migrations(version) VALUES (20261216173000);
INSERT INTO schema_migrations(version) VALUES (20261216173100);
INSERT INTO schema_migrations(version) VALUES (20261216173200);
INSERT INTO schema_migrations(version) VALUES (20261216173300);
INSERT INTO schema_migrations(version) VALUES (20261216173400);
INSERT INTO schema_migrations(version) VALUES (20261216173500);
INSERT INTO schema_migrations(version) VALUES (20261216173600);
INSERT INTO schema_migrations(version) VALUES (20261216173700);
INSERT INTO schema_migrations(version) VALUES (20261216173800);
INSERT INTO schema_migrations(version) VALUES (20261216180000);
INSERT INTO schema_migrations(version) VALUES (20261216184100);
INSERT INTO schema_migrations(version) VALUES (20261216185100);
INSERT INTO schema_migrations(version) VALUES (20261216190200);
INSERT INTO schema_migrations(version) VALUES (20261216203600);
INSERT INTO schema_migrations(version) VALUES (20261216210000);
INSERT INTO schema_migrations(version) VALUES (20261216211500);
INSERT INTO schema_migrations(version) VALUES (20261216213500);
INSERT INTO schema_migrations(version) VALUES (20261216214500);
INSERT INTO schema_migrations(version) VALUES (20261216215500);
INSERT INTO schema_migrations(version) VALUES (20261216220500);
INSERT INTO schema_migrations(version) VALUES (20261216222400);
INSERT INTO schema_migrations(version) VALUES (20261216224700);
INSERT INTO schema_migrations(version) VALUES (20261216234000);
INSERT INTO schema_migrations(version) VALUES (20261216235500);
INSERT INTO schema_migrations(version) VALUES (20261217000500);
INSERT INTO schema_migrations(version) VALUES (20261217002500);
INSERT INTO schema_migrations(version) VALUES (20261217005500);
INSERT INTO schema_migrations(version) VALUES (20261217022000);
INSERT INTO schema_migrations(version) VALUES (20261217030000);
INSERT INTO schema_migrations(version) VALUES (20261217151000);
INSERT INTO schema_migrations(version) VALUES (20261217165500);
INSERT INTO schema_migrations(version) VALUES (20261217195000);
INSERT INTO schema_migrations(version) VALUES (20261217221500);
INSERT INTO schema_migrations(version) VALUES (20261218003000);
INSERT INTO schema_migrations(version) VALUES (20261218011000);
INSERT INTO schema_migrations(version) VALUES (20261218093000);
INSERT INTO schema_migrations(version) VALUES (20261218101500);
INSERT INTO schema_migrations(version) VALUES (20261218104500);
INSERT INTO schema_migrations(version) VALUES (20261218110000);
INSERT INTO schema_migrations(version) VALUES (20261219000000);
INSERT INTO schema_migrations(version) VALUES (20261220000000);
INSERT INTO schema_migrations(version) VALUES (20261220010000);
INSERT INTO schema_migrations(version) VALUES (20261220150000);
INSERT INTO schema_migrations(version) VALUES (20261223123000);
INSERT INTO schema_migrations(version) VALUES (20261227003000);
INSERT INTO schema_migrations(version) VALUES (20261227020000);
INSERT INTO schema_migrations(version) VALUES (20261228043237);
INSERT INTO schema_migrations(version) VALUES (20261228071019);
INSERT INTO schema_migrations(version) VALUES (20261228104639);
INSERT INTO schema_migrations(version) VALUES (20261228120813);
INSERT INTO schema_migrations(version) VALUES (20261229145113);
INSERT INTO schema_migrations(version) VALUES (20261229203640);
INSERT INTO schema_migrations(version) VALUES (20261231180000);
