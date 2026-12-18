-- Unread badges and push delivery evaluate presence at different instants.
-- Keep the visit deadline inclusive (microseconds) and expiry exclusive (seconds).
CREATE VIEW room_presences AS
SELECT v.room_id, v.user_id, v.present_until, s.expires_at
FROM visits v JOIN sessions s ON s.id = v.session_id AND s.user_id = v.user_id
WHERE v.present_until IS NOT NULL;

---- create above / drop below ----

DROP VIEW room_presences;
