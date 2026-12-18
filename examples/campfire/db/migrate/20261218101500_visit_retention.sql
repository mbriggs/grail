-- A socket can disappear without closing its visit. Session deadlines
-- are fixed at sign-in, even when the device refreshes its activity.
ALTER TABLE visits ADD COLUMN retire_at INTEGER NOT NULL DEFAULT 0;
UPDATE visits SET retire_at = (SELECT expires_at FROM sessions WHERE id = visits.session_id);
CREATE INDEX visits_retirement ON visits(retire_at);

---- create above / drop below ----

DROP INDEX visits_retirement;
ALTER TABLE visits DROP COLUMN retire_at;
