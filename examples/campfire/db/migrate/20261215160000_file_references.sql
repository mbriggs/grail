-- A quote follows the uploaded bytes across message edits. Replacing the
-- file allocates a new identity, even when its filename stays the same.
ALTER TABLE message_files ADD COLUMN file_id uuid DEFAULT gen_random_uuid() UNIQUE NOT NULL;

---- create above / drop below ----

ALTER TABLE message_files DROP COLUMN file_id;
