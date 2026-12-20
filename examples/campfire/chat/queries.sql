-- name: ReindexPage :many
-- params: after int64, size int
-- result: id int64, body string, filename string
SELECT m.id, m.body, coalesce(f.filename, '') AS filename
FROM messages m LEFT JOIN message_files f ON f.message_id = m.id
WHERE m.id > :after ORDER BY m.id LIMIT :size;

-- name: removeAbandonedMessage :execrows
-- params: room int64
DELETE FROM messages WHERE id=(
 SELECT id FROM messages WHERE room_id=:room ORDER BY created_at,id LIMIT 1) AND NOT EXISTS (SELECT 1 FROM memberships WHERE room_id=:room);

-- name: removeAbandonedRoom :exec
-- params: room int64
DELETE FROM rooms WHERE id=:room AND NOT EXISTS (SELECT 1 FROM memberships WHERE room_id=:room);

-- name: writeFile :one
-- params: message int64, filename string, size int64, preview *[]byte, media string, width int64, height int64
-- result: file_id string
INSERT INTO message_files
 (message_id,filename,byte_size,preview,media_type,preview_width,preview_height)
 VALUES(:message,:filename,:size,:preview,:media,:width,:height)
 ON CONFLICT(message_id) DO UPDATE SET
 file_id=excluded.file_id, filename=excluded.filename, byte_size=excluded.byte_size,
 media_type=excluded.media_type, preview=excluded.preview, preview_width=excluded.preview_width,
 preview_height=excluded.preview_height, playable_size=NULL, duration=NULL
 RETURNING file_id;

-- name: writeFilePart :exec
-- params: owner int64, position int64, data []byte
INSERT INTO message_file_parts(message_id,position,data) VALUES(:owner,:position,:data)
 ON CONFLICT(message_id,position) DO UPDATE SET data=excluded.data
 WHERE message_file_parts.data <> excluded.data;

-- name: clearFileHooks :exec
-- params: message int64
DELETE FROM webhook_deliveries WHERE message_id=:message;

-- name: clearVideoParts :exec
-- params: message int64
DELETE FROM message_video_parts WHERE message_id=:message;

-- name: trimFileParts :exec
-- params: message int64, first int64
DELETE FROM message_file_parts WHERE message_id=:message AND position>=:first;

-- name: writeImportPart :exec
-- params: owner int64, position int64, data []byte
INSERT INTO import_parts(import_run_id,position,data) VALUES(:owner,:position,:data);

-- name: writeVideoPart :exec
-- params: owner int64, position int64, data []byte
INSERT INTO message_video_parts(message_id,position,data) VALUES(:owner,:position,:data);

-- name: pendingMedia :one
-- params: message int64
-- result: byte_size int64, media_type string, file_id string
SELECT byte_size,media_type,file_id FROM message_files
 WHERE message_id=:message AND preview IS NULL AND playable_size IS NULL AND duration IS NULL;

-- name: saveDuration :exec
-- params: duration float64, message int64, file string
UPDATE message_files SET duration=:duration WHERE message_id=:message AND file_id=:file AND duration IS NULL;

-- name: savePlayback :one
-- params: preview []byte, size *int64, width int64, height int64, message int64, file string
-- result: filename string
UPDATE message_files SET preview=:preview,playable_size=:size,preview_width=:width,preview_height=:height
 WHERE message_id=:message AND file_id=:file AND preview IS NULL AND playable_size IS NULL
 RETURNING filename;

-- name: originalPart :one
-- params: position int64, message int64, file string
-- result: data []byte
SELECT p.data FROM message_files f
 LEFT JOIN message_file_parts p ON p.message_id=f.message_id AND p.position=:position
 WHERE f.message_id=:message AND f.file_id=:file;

-- name: joinImportedRoom :exec
-- params: room int64, author int64
INSERT INTO memberships(room_id,user_id) VALUES(:room,:author) ON CONFLICT DO NOTHING;

-- name: quotedMessage :one
-- params: key string, room int64
-- result: id int64, body string, filename string, name string
SELECT m.id,m.body,coalesce(f.filename,'') AS filename,u.name FROM import_origins o
 JOIN messages m ON m.id=o.message_id JOIN users u ON u.id=m.creator_id
 LEFT JOIN message_files f ON f.message_id=m.id
 WHERE o.key=:key AND m.room_id=:room;

-- name: insertEmoji :execrows
-- params: actor int64, name string, data []byte, media string
INSERT INTO custom_emojis(creator_id,name,image,content_type)
 VALUES(:actor,:name,:data,:media) ON CONFLICT(name) DO NOTHING;

-- name: consumeWebhook :one
-- params: id int64
-- result: room_id int64, bot_id int64
DELETE FROM webhook_deliveries WHERE id=:id RETURNING room_id,bot_id;

-- name: enterRoom :one
-- params: until int64, room int64, digest string, now int64
-- result: id int64, user_id int64
INSERT INTO visits(room_id,user_id,session_id,present_until,retire_at)
 SELECT m.room_id,m.user_id,s.id,:until,s.expires_at FROM sessions s JOIN users u ON u.id=s.user_id
 JOIN memberships m ON m.user_id=u.id WHERE m.room_id=:room AND s.token_digest=:digest
 AND s.expires_at>:now AND u.status='active' AND u.role<>'bot'
 RETURNING id,user_id;

-- name: renewVisit :one
-- params: until int64, id int64, user int64, room int64, present bool, now int64
-- result: id int64
UPDATE visits SET present_until=:until WHERE id=:id AND user_id=:user AND room_id=:room
 AND (:present OR present_until IS NOT NULL) AND EXISTS (
 SELECT 1 FROM sessions s JOIN users u ON s.user_id=u.id
 WHERE s.id=visits.session_id AND s.expires_at>:now AND u.status='active')
 RETURNING id;

-- name: deleteBannedPage :many
-- params: user int64, through int64, size int
-- result: id int64, room_id int64
DELETE FROM messages WHERE id IN (
 SELECT id FROM messages WHERE creator_id=:user AND id<=:through ORDER BY id LIMIT :size)
 RETURNING id, room_id;

-- name: filePreview :one
-- params: room int64, message int64, user int64, file string
-- result: preview []byte
SELECT f.preview FROM message_files f
JOIN messages m ON m.id=f.message_id
JOIN memberships a ON a.room_id=m.room_id
JOIN users u ON u.id=a.user_id AND u.status='active'
WHERE m.room_id=:room AND m.id=:message AND u.id=:user
AND (:file='' OR f.file_id=:file) AND f.preview IS NOT NULL;

-- name: fileMetadata :one
-- params: room int64, message int64, user int64, file string
-- result: filename string, byte_size int64, file_id string, access_id string
SELECT f.filename,f.byte_size,f.file_id,a.access_id FROM message_files f
JOIN messages m ON m.id=f.message_id
JOIN memberships a ON a.room_id=m.room_id
JOIN users u ON u.id=a.user_id AND u.status='active'
WHERE m.room_id=:room AND m.id=:message AND u.id=:user
AND (:file='' OR f.file_id=:file);

-- name: playbackMetadata :one
-- params: room int64, message int64, user int64, file string
-- result: playable_size int64, file_id string, access_id string
SELECT f.playable_size,f.file_id,a.access_id FROM message_files f
JOIN messages m ON m.id=f.message_id
JOIN memberships a ON a.room_id=m.room_id
JOIN users u ON u.id=a.user_id AND u.status='active'
WHERE m.room_id=:room AND m.id=:message AND u.id=:user
AND (:file='' OR f.file_id=:file) AND f.playable_size IS NOT NULL;

-- name: fileChunk :one
-- params: room int64, message int64, user int64, file string, position int64, access string
-- result: data []byte
SELECT p.data FROM message_file_parts p JOIN message_files f USING(message_id)
JOIN messages m ON m.id=f.message_id
JOIN memberships a ON a.room_id=m.room_id
JOIN users u ON u.id=a.user_id AND u.status='active'
WHERE m.room_id=:room AND m.id=:message AND u.id=:user
AND p.position=:position AND f.file_id=:file AND a.access_id=:access;

-- name: videoChunk :one
-- params: room int64, message int64, user int64, file string, position int64, access string
-- result: data []byte
SELECT p.data FROM message_video_parts p JOIN message_files f USING(message_id)
JOIN messages m ON m.id=f.message_id
JOIN memberships a ON a.room_id=m.room_id
JOIN users u ON u.id=a.user_id AND u.status='active'
WHERE m.room_id=:room AND m.id=:message AND u.id=:user
AND p.position=:position AND f.file_id=:file AND a.access_id=:access;

-- name: listEmojis :many
-- params: actor int64
-- into: Emoji
SELECT e.id,e.name,u.role='administrator' OR e.creator_id IS u.id AS removable
FROM custom_emojis e JOIN users u ON u.id=:actor AND u.status='active'
ORDER BY e.name;

-- name: canRemoveEmoji :one
-- params: actor int64, id int64
-- result: allowed bool
SELECT u.role='administrator' OR e.creator_id IS u.id AS allowed
FROM custom_emojis e JOIN users u ON u.id=:actor AND u.status='active' WHERE e.id=:id;

-- name: emojiCodes :each
-- params: names []string
-- result: name string, id int64
SELECT name,id FROM custom_emojis WHERE name IN (SELECT value FROM json_each(:names));

-- name: matchEmojis :each
-- params: term string
-- result: id int64, name string
SELECT id,name FROM custom_emojis WHERE instr(name,:term)>0
ORDER BY instr(name,:term)=1 DESC,name LIMIT 20;

-- name: writeIndex :exec
-- params: id int64, body string
INSERT OR REPLACE INTO message_search_index(rowid,body) VALUES(:id,:body);

-- name: indexPage :exec
-- params: ids []int64, bodies []string
INSERT OR REPLACE INTO message_search_index(rowid,body)
SELECT json_extract(:ids,'$['||bodies.key||']'), bodies.value FROM json_each(:bodies) bodies;

-- name: readInvolvement :one
-- params: user int64, room int64
-- into: Involvement
SELECT r.id AS room_id,m.involvement AS mode,r.type='Rooms::Direct' AS direct
FROM rooms r JOIN memberships m ON m.room_id=r.id
JOIN users viewer ON viewer.id=m.user_id
WHERE viewer.id=:user AND viewer.status='active' AND r.id=:room;

-- name: markReadersUnread :each
-- params: created int64, room int64, seconds int64, creator int64, direct bool
-- result: user_id int64
UPDATE memberships SET unread_at=:created
WHERE room_id=:room AND involvement<>'invisible'
AND user_id<>:creator AND (unread_at IS NULL OR :direct)
AND NOT EXISTS (SELECT 1 FROM room_presences v
 WHERE v.room_id=:room AND v.user_id=memberships.user_id
 AND v.present_until>=:created AND v.expires_at>:seconds)
RETURNING user_id;

-- name: liveReaders :each
-- params: created int64, room int64, seconds int64
-- result: user_id int64
SELECT user_id FROM memberships WHERE room_id=:room AND involvement<>'invisible'
AND EXISTS (SELECT 1 FROM room_presences v
 WHERE v.room_id=:room AND v.user_id=memberships.user_id
 AND v.present_until>=:created AND v.expires_at>:seconds);

-- name: directWebhooks :many
-- params: message int64, room int64, creator int64
-- result: id int64
INSERT INTO webhook_deliveries(message_id,room_id,bot_id)
SELECT :message,a.room_id,b.user_id FROM memberships a JOIN bot_credentials b ON b.user_id=a.user_id
JOIN users u ON u.id=b.user_id
WHERE a.room_id=:room AND b.webhook_url<>'' AND b.user_id<>:creator AND u.status='active' AND u.role='bot'
RETURNING id;

-- name: mentionedWebhooks :many
-- params: message int64, room int64, creator int64, refs []string
-- result: id int64
INSERT INTO webhook_deliveries(message_id,room_id,bot_id)
SELECT :message,a.room_id,b.user_id FROM memberships a JOIN bot_credentials b ON b.user_id=a.user_id
JOIN users u ON u.id=b.user_id
WHERE a.room_id=:room AND b.webhook_url<>'' AND b.user_id<>:creator AND u.status='active' AND u.role='bot'
AND a.user_id IN (SELECT value FROM json_each(:refs)) RETURNING id;

-- name: webhookMessage :one
-- params: delivery int64
-- result: user_id int64, token string, webhook_url string, author_id int64, name string, room_id int64, room_name *string, message_id int64, body string, filename string
SELECT b.user_id,b.token,b.webhook_url,u.id AS author_id,u.name,r.id AS room_id,
 CASE WHEN r.type<>'Rooms::Direct' THEN r.name END AS room_name,m.id AS message_id,m.body,coalesce(f.filename,'') AS filename
FROM webhook_deliveries d JOIN bot_credentials b ON b.user_id=d.bot_id
JOIN users bot ON bot.id=b.user_id AND bot.role='bot' AND bot.status='active'
JOIN messages m ON m.id=d.message_id AND m.room_id=d.room_id
JOIN rooms r ON r.id=m.room_id JOIN users u ON u.id=m.creator_id
LEFT JOIN message_files f ON f.message_id=m.id WHERE d.id=:delivery;

-- name: pushMessage :one
-- params: message int64
-- result: body string, created_at int64, room_id int64, creator_id int64, author string, room string, kind string, filename string
SELECT m.body,m.created_at,m.room_id,m.creator_id,u.name AS author,r.name AS room,r.type AS kind,coalesce(f.filename,'') AS filename
FROM messages m LEFT JOIN message_files f ON f.message_id=m.id
JOIN users u ON u.id=m.creator_id JOIN rooms r ON r.id=m.room_id WHERE m.id=:message;

-- name: roomDevices :many
-- params: room int64, user int64, device int64, creator int64, mentions []string, now int64, seconds int64, size int
-- into: pushDevice
SELECT p.id,p.user_id,p.endpoint,p.p256dh_key,p.auth_key,p.updated_at,
 (SELECT count(*) FROM memberships WHERE user_id=p.user_id AND unread_at IS NOT NULL) AS badge
FROM active_push_devices p JOIN memberships m ON m.user_id=p.user_id AND m.room_id=:room
WHERE (m.user_id,p.id)>(:user,:device) AND p.user_id<>:creator
AND (m.involvement='everything' OR (m.involvement='mentions' AND p.user_id IN (SELECT value FROM json_each(:mentions))))
AND NOT EXISTS (SELECT 1 FROM room_presences v
 WHERE v.room_id=m.room_id AND v.user_id=m.user_id AND v.present_until>=:now AND v.expires_at>:seconds)
ORDER BY m.user_id,p.id LIMIT :size;

-- name: testDevices :many
-- params: device int64, user int64
-- into: pushDevice
SELECT p.id,p.user_id,p.endpoint,p.p256dh_key,p.auth_key,p.updated_at,
 (SELECT count(*) FROM memberships WHERE user_id=p.user_id AND unread_at IS NOT NULL) AS badge
FROM active_push_devices p WHERE p.id=:device AND p.user_id=:user;

-- name: existingDirect :one
-- params: users []int64, viewer int64, archived bool
-- into: Room
WITH wanted AS (SELECT DISTINCT value FROM json_each(:users)),
eligible AS (SELECT id FROM users WHERE id IN (SELECT value FROM wanted) AND (:archived OR status='active'))
SELECT r.* FROM rooms r JOIN memberships m ON m.room_id=r.id
WHERE r.type='Rooms::Direct' AND r.id IN (SELECT room_id FROM memberships WHERE user_id=:viewer)
GROUP BY r.id HAVING count(*)=(SELECT count(*) FROM wanted)
AND count(*) FILTER (WHERE m.user_id IN (SELECT id FROM eligible))=count(*) ORDER BY r.id LIMIT 1;

-- name: revokeMembers :many
-- params: room int64, keep []int64
-- result: user_id int64
DELETE FROM memberships WHERE room_id=:room
AND user_id NOT IN (SELECT value FROM json_each(:keep)) RETURNING user_id;

-- name: grantOpen :exec
-- params: room int64
INSERT INTO memberships(room_id,user_id,involvement)
SELECT :room,id,'mentions' FROM chat_directory WHERE true
ON CONFLICT(room_id,user_id) DO NOTHING;

-- name: grantSelected :exec
-- params: room int64, mode string, members []int64, archived bool
INSERT INTO memberships(room_id,user_id,involvement)
SELECT :room,id,:mode FROM users
WHERE id IN (SELECT value FROM json_each(:members)) AND (:archived OR status='active')
ON CONFLICT(room_id,user_id) DO NOTHING;

-- name: directParticipants :each
-- params: room int64
-- into: participant
SELECT u.id,u.name,a.version,CASE WHEN u.status='active' THEN u.bio END AS bio,true AS selected
FROM memberships m JOIN users u ON u.id=m.user_id LEFT JOIN avatars a ON a.user_id=u.id
WHERE m.room_id=:room ORDER BY u.id;

-- name: selectablePeople :each
-- params: viewer int64, direct bool
-- into: participant
SELECT id,name,avatar_version AS version,bio,false AS selected FROM chat_directory
WHERE NOT :direct OR id<>:viewer ORDER BY lower(name),id;

-- name: closedRoomPeople :each
-- params: room int64
-- into: participant
SELECT u.id,u.name,u.avatar_version AS version,u.bio,m.user_id IS NOT NULL AS selected
FROM chat_directory u LEFT JOIN memberships m ON m.user_id=u.id AND m.room_id=:room
ORDER BY selected DESC,lower(u.name),u.id;

-- name: sidebarParticipants :each
-- params: viewer int64
-- result: room_id *int64, id int64, name string, secret []byte, version *int64
WITH participants AS (
 SELECT mine.room_id,other.user_id FROM memberships mine
 JOIN rooms r ON r.id=mine.room_id AND r.type='Rooms::Direct'
 JOIN memberships other ON other.room_id=mine.room_id
 WHERE mine.user_id=:viewer
), suggestions AS (
 SELECT id FROM users WHERE status='active' AND id<>:viewer AND id NOT IN (SELECT user_id FROM participants)
 ORDER BY id LIMIT max(0,19-(SELECT count(DISTINCT user_id) FROM participants))
), people AS (
 SELECT room_id,user_id FROM participants WHERE user_id<>:viewer OR room_id NOT IN
   (SELECT room_id FROM participants WHERE user_id<>:viewer)
 UNION ALL SELECT NULL,id FROM suggestions
 UNION ALL SELECT NULL,:viewer
)
SELECT p.room_id,u.id,u.name,(SELECT secret FROM mention_keys WHERE account_id=1) AS secret,
 (SELECT version FROM avatars WHERE user_id=u.id) AS version
 FROM users u JOIN users viewer ON viewer.id=:viewer AND viewer.status='active'
 JOIN people p ON p.user_id=u.id ORDER BY p.room_id,u.id;

-- name: roomDirectory :each
-- params: viewer int64, recent bool
-- result: id int64, name string, kind string, mode string, unread bool
SELECT r.id,
 CASE WHEN r.type='Rooms::Direct' THEN coalesce(
   (SELECT group_concat(name, CASE WHEN following IS NOT NULL THEN ', ' WHEN pos = 2 THEN ' and ' ELSE ', and ' END)
    FROM (SELECT u.name, row_number() OVER members AS pos, lead(other.user_id) OVER members AS following
          FROM memberships other JOIN users u ON other.user_id=u.id
          WHERE other.room_id=r.id AND other.user_id<>viewer.id
          WINDOW members AS (ORDER BY other.user_id) ORDER BY other.user_id)), viewer.name)
 ELSE r.name END AS name,r.type AS kind,m.involvement AS mode,m.unread_at IS NOT NULL AS unread

 FROM rooms r JOIN memberships m ON m.room_id=r.id
 JOIN users viewer ON viewer.id=m.user_id WHERE viewer.id=:viewer AND viewer.status='active'
ORDER BY :recent AND r.type='Rooms::Direct' DESC,
 CASE WHEN :recent AND r.type='Rooms::Direct' THEN r.updated_at END DESC,lower(r.name),r.id;

-- name: roomHeader :one
-- params: viewer int64, room int64
-- result: name string, kind string, involvement string, has_emoji bool, voice_notes_enabled bool, can_administer bool, bot bool
SELECT
 CASE WHEN r.type='Rooms::Direct' THEN coalesce(
   (SELECT group_concat(name, CASE WHEN following IS NOT NULL THEN ', ' WHEN pos = 2 THEN ' and ' ELSE ', and ' END)
    FROM (SELECT u.name, row_number() OVER members AS pos, lead(other.user_id) OVER members AS following
          FROM memberships other JOIN users u ON other.user_id=u.id
          WHERE other.room_id=r.id AND other.user_id<>viewer.id
          WINDOW members AS (ORDER BY other.user_id) ORDER BY other.user_id)), viewer.name)
 ELSE r.name END AS name,r.type AS kind,m.involvement,
 EXISTS(SELECT 1 FROM custom_emojis) AS has_emoji,
 (SELECT voice_notes_enabled FROM accounts WHERE id=1) AS voice_notes_enabled,
 viewer.role='administrator' OR r.creator_id=viewer.id AS can_administer,
 viewer.role='bot' AS bot

 FROM rooms r JOIN memberships m ON m.room_id=r.id
 JOIN users viewer ON viewer.id=m.user_id WHERE viewer.id=:viewer AND viewer.status='active' AND r.id=:room;

-- name: postingMember :one
-- params: room int64, user int64
-- result: name string, bio string, direct bool, secret []byte, version *int64
SELECT u.name,u.bio,r.type='Rooms::Direct' AS direct,(SELECT secret FROM mention_keys WHERE account_id=1) AS secret,
 (SELECT version FROM avatars WHERE user_id=u.id) AS version
FROM memberships m JOIN users u ON u.id=m.user_id JOIN rooms r ON r.id=m.room_id
WHERE m.room_id=:room AND m.user_id=:user AND u.status='active';

-- name: boostMember :one
-- params: message int64, viewer int64
-- result: room_id int64, name string, bio string, secret []byte, version *int64
SELECT m.room_id,u.name,u.bio,(SELECT secret FROM mention_keys WHERE account_id=1) AS secret,
 (SELECT version FROM avatars WHERE user_id=u.id) AS version
FROM messages m JOIN memberships a ON a.room_id=m.room_id JOIN users u ON u.id=a.user_id
WHERE m.id=:message AND u.id=:viewer AND u.status='active';

-- name: pageBoosts :each
-- params: viewer int64, messages []int64
-- result: id int64, message_id int64, booster_id int64, name string, bio string, content string, secret []byte, version *int64
SELECT b.id,b.message_id,b.booster_id,u.name,u.bio,b.content,(SELECT secret FROM mention_keys WHERE account_id=1) AS secret,
 (SELECT version FROM avatars WHERE user_id=u.id) AS version
FROM boosts b JOIN messages m ON m.id=b.message_id JOIN memberships a ON a.room_id=m.room_id
JOIN users u ON u.id=b.booster_id WHERE a.user_id=:viewer AND b.message_id IN (SELECT value FROM json_each(:messages))
ORDER BY b.message_id,b.created_at,b.id;

-- name: attachmentLabels :each
-- params: wanted string
-- result: room int64, id string, name string, size int64, user_id *int64, avatar_version *int64, bio string
WITH wanted(room,id) AS (
 SELECT CAST(r.key AS INTEGER), ref.value FROM json_each(:wanted) r CROSS JOIN json_each(r.value) ref
 )
 SELECT w.room,w.id,u.name,0 AS size,u.id AS user_id,u.avatar_version,u.bio FROM wanted w
 CROSS JOIN memberships m ON m.room_id=w.room AND m.user_id=w.id
 JOIN chat_directory u ON u.id=m.user_id
 UNION ALL SELECT w.room,w.id,':'||e.name||':',0,NULL,NULL,'' FROM wanted w
 CROSS JOIN custom_emojis e ON e.id=substr(w.id,7) WHERE w.id GLOB 'emoji:*'
 UNION ALL SELECT w.room,w.id,f.filename,f.byte_size,NULL,NULL,''
 FROM wanted w CROSS JOIN message_files f ON f.file_id=substr(w.id,6)
 JOIN messages m ON m.id=f.message_id AND m.room_id=w.room WHERE w.id GLOB 'file:*';

-- name: directoryCandidates :each
-- params: viewer int64
-- into: candidate
SELECT u.id,u.name,u.avatar_version FROM chat_directory u
JOIN chat_directory viewer ON viewer.id=:viewer
ORDER BY lower(u.name),u.id;

-- name: roomCandidates :each
-- params: viewer int64, room int64
-- into: candidate
SELECT u.id,u.name,u.avatar_version FROM chat_directory u
JOIN chat_directory viewer ON viewer.id=:viewer
JOIN memberships m ON u.id=m.user_id
JOIN memberships access ON access.room_id=m.room_id AND access.user_id=viewer.id
WHERE m.room_id=:room
ORDER BY lower(u.name),u.id;

-- name: checkMessageCursor :one
-- params: viewer int64, room int64, cursor int64
-- result: id int64
SELECT m.id FROM messages m
 JOIN memberships a ON a.room_id=m.room_id AND a.user_id=:viewer
 JOIN users viewer ON viewer.id=a.user_id AND viewer.status='active'
 WHERE m.room_id=:room AND m.id=:cursor;

-- name: latestPosts :many
-- params: viewer int64, room int64, size int
-- into: postRow
SELECT m.id,m.room_id,m.body,m.client_message_id AS client_id,u.name AS author,u.bio AS author_bio,m.creator_id,
 coalesce(f.filename,'') AS filename,coalesce(f.media_type,'') AS media_type,f.preview IS NOT NULL AS has_preview,
 coalesce(f.preview_width,0) AS preview_width,coalesce(f.preview_height,0) AS preview_height,f.playable_size IS NOT NULL AS has_playback,
 coalesce(f.duration,0) AS duration,coalesce(f.file_id,'') AS file_id,m.created_at,(SELECT secret FROM mention_keys WHERE account_id=1) AS secret,
 (SELECT version FROM avatars WHERE user_id=u.id) AS version,'' AS room_name,false AS allowed,false AS has_emoji
FROM messages m LEFT JOIN message_files f ON f.message_id=m.id JOIN users u ON u.id=m.creator_id
 JOIN memberships a ON a.room_id=m.room_id AND a.user_id=:viewer
 JOIN users viewer ON viewer.id=a.user_id AND viewer.status='active'
 WHERE m.room_id=:room
ORDER BY m.created_at DESC,m.id DESC LIMIT :size;

-- name: beforePosts :many
-- params: viewer int64, room int64, cursor int64, size int
-- into: postRow
SELECT m.id,m.room_id,m.body,m.client_message_id AS client_id,u.name AS author,u.bio AS author_bio,m.creator_id,
 coalesce(f.filename,'') AS filename,coalesce(f.media_type,'') AS media_type,f.preview IS NOT NULL AS has_preview,
 coalesce(f.preview_width,0) AS preview_width,coalesce(f.preview_height,0) AS preview_height,f.playable_size IS NOT NULL AS has_playback,
 coalesce(f.duration,0) AS duration,coalesce(f.file_id,'') AS file_id,m.created_at,(SELECT secret FROM mention_keys WHERE account_id=1) AS secret,
 (SELECT version FROM avatars WHERE user_id=u.id) AS version,'' AS room_name,false AS allowed,false AS has_emoji
FROM messages m LEFT JOIN message_files f ON f.message_id=m.id JOIN users u ON u.id=m.creator_id
 JOIN memberships a ON a.room_id=m.room_id AND a.user_id=:viewer
 JOIN users viewer ON viewer.id=a.user_id AND viewer.status='active'
 WHERE m.room_id=:room AND (m.created_at,m.id) < (SELECT created_at,id FROM messages WHERE room_id=:room AND id=:cursor)
ORDER BY m.created_at DESC,m.id DESC LIMIT :size;

-- name: afterPosts :many
-- params: viewer int64, room int64, cursor int64, size int
-- into: postRow
SELECT m.id,m.room_id,m.body,m.client_message_id AS client_id,u.name AS author,u.bio AS author_bio,m.creator_id,
 coalesce(f.filename,'') AS filename,coalesce(f.media_type,'') AS media_type,f.preview IS NOT NULL AS has_preview,
 coalesce(f.preview_width,0) AS preview_width,coalesce(f.preview_height,0) AS preview_height,f.playable_size IS NOT NULL AS has_playback,
 coalesce(f.duration,0) AS duration,coalesce(f.file_id,'') AS file_id,m.created_at,(SELECT secret FROM mention_keys WHERE account_id=1) AS secret,
 (SELECT version FROM avatars WHERE user_id=u.id) AS version,'' AS room_name,false AS allowed,false AS has_emoji
FROM messages m LEFT JOIN message_files f ON f.message_id=m.id JOIN users u ON u.id=m.creator_id
 JOIN memberships a ON a.room_id=m.room_id AND a.user_id=:viewer
 JOIN users viewer ON viewer.id=a.user_id AND viewer.status='active'
 WHERE m.room_id=:room AND (m.created_at,m.id) > (SELECT created_at,id FROM messages WHERE room_id=:room AND id=:cursor)
ORDER BY m.created_at,m.id LIMIT :size;

-- name: latestBotPosts :many
-- params: viewer int64, room int64, size int
-- into: botPostRow
SELECT m.id,m.created_at,m.body,coalesce(f.filename,'') AS filename,u.id AS creator_id,u.name,u.role,(SELECT secret FROM mention_keys WHERE account_id=1) AS secret,
 (SELECT version FROM avatars WHERE user_id=u.id) AS version
FROM messages m LEFT JOIN message_files f ON f.message_id=m.id JOIN users u ON u.id=m.creator_id
 JOIN memberships a ON a.room_id=m.room_id AND a.user_id=:viewer
 JOIN users viewer ON viewer.id=a.user_id AND viewer.status='active'
 WHERE m.room_id=:room
ORDER BY m.created_at DESC,m.id DESC LIMIT :size;

-- name: beforeBotPosts :many
-- params: viewer int64, room int64, cursor int64, size int
-- into: botPostRow
SELECT m.id,m.created_at,m.body,coalesce(f.filename,'') AS filename,u.id AS creator_id,u.name,u.role,(SELECT secret FROM mention_keys WHERE account_id=1) AS secret,
 (SELECT version FROM avatars WHERE user_id=u.id) AS version
FROM messages m LEFT JOIN message_files f ON f.message_id=m.id JOIN users u ON u.id=m.creator_id
 JOIN memberships a ON a.room_id=m.room_id AND a.user_id=:viewer
 JOIN users viewer ON viewer.id=a.user_id AND viewer.status='active'
 WHERE m.room_id=:room AND (m.created_at,m.id) < (SELECT created_at,id FROM messages WHERE room_id=:room AND id=:cursor)
ORDER BY m.created_at DESC,m.id DESC LIMIT :size;

-- name: afterBotPosts :many
-- params: viewer int64, room int64, cursor int64, size int
-- into: botPostRow
SELECT m.id,m.created_at,m.body,coalesce(f.filename,'') AS filename,u.id AS creator_id,u.name,u.role,(SELECT secret FROM mention_keys WHERE account_id=1) AS secret,
 (SELECT version FROM avatars WHERE user_id=u.id) AS version
FROM messages m LEFT JOIN message_files f ON f.message_id=m.id JOIN users u ON u.id=m.creator_id
 JOIN memberships a ON a.room_id=m.room_id AND a.user_id=:viewer
 JOIN users viewer ON viewer.id=a.user_id AND viewer.status='active'
 WHERE m.room_id=:room AND (m.created_at,m.id) > (SELECT created_at,id FROM messages WHERE room_id=:room AND id=:cursor)
ORDER BY m.created_at,m.id LIMIT :size;

-- name: aroundPosts :many
-- params: viewer int64, room int64, shown []int64, size int
-- into: postRow
WITH anchor AS (
 SELECT m.created_at,m.id FROM json_each(:shown) shown CROSS JOIN messages m
 WHERE m.id=shown.value AND m.room_id=:room ORDER BY shown.key LIMIT 1
) SELECT m.id,m.room_id,m.body,m.client_message_id AS client_id,u.name AS author,u.bio AS author_bio,m.creator_id,
 coalesce(f.filename,'') AS filename,coalesce(f.media_type,'') AS media_type,f.preview IS NOT NULL AS has_preview,
 coalesce(f.preview_width,0) AS preview_width,coalesce(f.preview_height,0) AS preview_height,f.playable_size IS NOT NULL AS has_playback,
 coalesce(f.duration,0) AS duration,coalesce(f.file_id,'') AS file_id,m.created_at,(SELECT secret FROM mention_keys WHERE account_id=1) AS secret,
 (SELECT version FROM avatars WHERE user_id=u.id) AS version,'' AS room_name,false AS allowed,false AS has_emoji
FROM messages m NOT INDEXED LEFT JOIN message_files f ON f.message_id=m.id JOIN users u ON u.id=m.creator_id
 JOIN memberships a ON a.room_id=m.room_id AND a.user_id=:viewer
 JOIN users viewer ON viewer.id=a.user_id AND viewer.status='active'
 WHERE m.room_id=:room AND m.id IN (
 SELECT id FROM (SELECT id FROM messages WHERE room_id=:room
 AND (created_at,id)<(SELECT created_at,id FROM anchor)
 ORDER BY created_at DESC,id DESC LIMIT :size)
 UNION ALL
 SELECT id FROM (SELECT id FROM messages WHERE room_id=:room
 AND (created_at,id)>=(SELECT created_at,id FROM anchor)
 ORDER BY created_at,id LIMIT (:size+1))
) ORDER BY m.created_at,m.id;

-- name: editAllowed :one
-- params: viewer int64, room int64, message int64, admin bool
-- result: allowed bool
SELECT m.creator_id=viewer.id OR (:admin AND viewer.role='administrator') AS allowed FROM messages m
 JOIN memberships a ON a.room_id=m.room_id
 JOIN users viewer ON viewer.id=a.user_id AND viewer.status='active'
 WHERE m.room_id=:room AND m.id=:message AND viewer.id=:viewer;

-- name: messageCard :one
-- params: viewer int64, room int64, message int64, admin bool
-- into: postRow
SELECT m.id,m.room_id,m.body,m.client_message_id AS client_id,u.name AS author,u.bio AS author_bio,m.creator_id,
 coalesce(f.filename,'') AS filename,coalesce(f.media_type,'') AS media_type,f.preview IS NOT NULL AS has_preview,
 coalesce(f.preview_width,0) AS preview_width,coalesce(f.preview_height,0) AS preview_height,f.playable_size IS NOT NULL AS has_playback,
 coalesce(f.duration,0) AS duration,coalesce(f.file_id,'') AS file_id,m.created_at,(SELECT secret FROM mention_keys WHERE account_id=1) AS secret,
 (SELECT version FROM avatars WHERE user_id=u.id) AS version,'' AS room_name,m.creator_id=viewer.id OR (:admin AND viewer.role='administrator') AS allowed,EXISTS(SELECT 1 FROM custom_emojis) AS has_emoji
FROM messages m LEFT JOIN message_files f ON f.message_id=m.id JOIN users u ON u.id=m.creator_id
 JOIN memberships a ON a.room_id=m.room_id
 JOIN users viewer ON viewer.id=a.user_id AND viewer.status='active'
 WHERE m.room_id=:room AND m.id=:message AND viewer.id=:viewer;

-- name: searchCards :many
-- params: viewer int64, match string
-- into: postRow
SELECT m.id,m.room_id,m.body,m.client_message_id AS client_id,u.name AS author,u.bio AS author_bio,m.creator_id,
 coalesce(f.filename,'') AS filename,coalesce(f.media_type,'') AS media_type,f.preview IS NOT NULL AS has_preview,
 coalesce(f.preview_width,0) AS preview_width,coalesce(f.preview_height,0) AS preview_height,f.playable_size IS NOT NULL AS has_playback,
 coalesce(f.duration,0) AS duration,coalesce(f.file_id,'') AS file_id,m.created_at,(SELECT secret FROM mention_keys WHERE account_id=1) AS secret,
 (SELECT version FROM avatars WHERE user_id=u.id) AS version,
 CASE WHEN r.type='Rooms::Direct' THEN coalesce(
   (SELECT group_concat(name, CASE WHEN following IS NOT NULL THEN ', ' WHEN pos = 2 THEN ' and ' ELSE ', and ' END)
    FROM (SELECT u.name, row_number() OVER members AS pos, lead(other.user_id) OVER members AS following
          FROM memberships other JOIN users u ON other.user_id=u.id
          WHERE other.room_id=r.id
          WINDOW members AS (ORDER BY other.user_id) ORDER BY other.user_id)), viewer.name)
 ELSE r.name END AS room_name,false AS allowed,false AS has_emoji
 FROM message_search_index idx CROSS JOIN messages m ON m.id=idx.rowid
 CROSS JOIN memberships a ON a.room_id=m.room_id AND a.user_id=:viewer
 JOIN rooms r ON r.id=m.room_id
 JOIN users viewer ON viewer.id=a.user_id AND viewer.status='active'
 JOIN users u ON u.id=m.creator_id
 LEFT JOIN message_files f ON f.message_id=m.id
 WHERE idx.body MATCH :match
 ORDER BY idx.rowid DESC LIMIT 100;
