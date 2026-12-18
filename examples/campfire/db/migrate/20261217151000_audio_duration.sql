ALTER TABLE message_files ADD COLUMN duration REAL CHECK (duration > 0);

-- Move pending and failed conversions with their queue's pause state.
UPDATE grail_jobs_pending SET queue='messages.media' WHERE queue='messages.video';
UPDATE grail_jobs_pauses SET queue='messages.media' WHERE queue='messages.video';

---- create above / drop below ----

UPDATE grail_jobs_pauses SET queue='messages.video' WHERE queue='messages.media';
UPDATE grail_jobs_pending SET queue='messages.video' WHERE queue='messages.media';
ALTER TABLE message_files DROP COLUMN duration;
