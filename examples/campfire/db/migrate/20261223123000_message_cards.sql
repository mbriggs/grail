-- One row per message with its author and file, as rooms, permalinks and
-- search display it. It hides nothing: every reader joins memberships.
-- Queries select m.* and read its columns by position. To change them, create a
-- view with a new name so the previous release keeps working during a deploy.
CREATE VIEW message_cards AS
SELECT m.id, m.room_id, m.body, m.client_message_id AS client_id, u.name AS author, u.bio AS author_bio, m.creator_id,
 coalesce(f.filename, '') AS filename, coalesce(f.media_type, '') AS media_type, f.preview IS NOT NULL AS has_preview,
 coalesce(f.preview_width, 0) AS preview_width, coalesce(f.preview_height, 0) AS preview_height,
 f.playable_size IS NOT NULL AS has_playback, coalesce(f.duration, 0) AS duration, coalesce(f.file_id, '') AS file_id,
 m.created_at, (SELECT secret FROM mention_keys WHERE account_id = 1) AS secret,
 (SELECT version FROM avatars WHERE user_id = u.id) AS version
FROM messages m LEFT JOIN message_files f ON f.message_id = m.id JOIN users u ON u.id = m.creator_id;

---- create above / drop below ----

DROP VIEW message_cards;
