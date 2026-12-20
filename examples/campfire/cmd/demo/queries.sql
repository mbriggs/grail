-- name: clearSessions :exec
DELETE FROM sessions;

-- name: markDemoReady :exec
INSERT INTO grail_metadata(key,value) VALUES ('campfire_demo','ready');

-- name: demoReady :one
-- result: ready bool
SELECT count(*)=2 AS ready FROM grail_metadata
WHERE (key='environment' AND value='development') OR (key='campfire_demo' AND value='ready');

-- name: seedUsers :exec
-- params: count int
WITH RECURSIVE series(n) AS (SELECT 1 WHERE :count>0 UNION ALL SELECT n+1 FROM series WHERE n<:count)
INSERT INTO users(name,email_address,password_digest)
SELECT 'Reader '||n, 'reader'||n||'@example.test', (SELECT password_digest FROM users WHERE id=1) FROM series;

-- name: seedRooms :exec
-- params: count int
WITH RECURSIVE series(n) AS (SELECT 1 WHERE :count>0 UNION ALL SELECT n+1 FROM series WHERE n<:count)
INSERT INTO rooms(name,type,creator_id)
SELECT 'Room '||(n+1), 'Rooms::Open', 1 FROM series;

-- name: seedMemberships :exec
INSERT INTO memberships(room_id,user_id)
SELECT rooms.id,users.id FROM rooms CROSS JOIN users WHERE rooms.id<>1 OR users.id<>1;

-- name: seedMessages :exec
-- params: count int, users int, start int64
WITH RECURSIVE series(n) AS (SELECT 1 WHERE :count>0 UNION ALL SELECT n+1 FROM series WHERE n<:count)
INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at)
SELECT rooms.id, 1+(n-1)%:users, 'Message '||n||' in '||rooms.name, 'demo-'||rooms.id||'-'||n, :start+n
FROM rooms CROSS JOIN series ORDER BY rooms.id,n;
