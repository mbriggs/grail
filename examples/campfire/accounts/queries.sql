-- name: joinOpenRooms :exec
-- params: user int64
INSERT INTO memberships(room_id,user_id)
 SELECT id,:user FROM rooms WHERE type='Rooms::Open';

-- name: reserveAccount :one
-- result: id int64
INSERT INTO accounts(id,name) VALUES(1,'Campfire') ON CONFLICT(id) DO NOTHING RETURNING id;

-- name: createLobby :one
-- params: user int64
-- result: id int64
INSERT INTO rooms(name,type,creator_id) VALUES('All Talk','Rooms::Open',:user) RETURNING id;

-- name: joinLobby :exec
-- params: user int64, room int64
INSERT INTO memberships(user_id,room_id) VALUES(:user,:room);

-- name: updateSettings :execrows
-- params: edit Settings, user int64
UPDATE accounts SET
 name=coalesce(:name,name),
 verify_email_addresses=coalesce(:verify_email_addresses,verify_email_addresses),
 voice_notes_enabled=coalesce(:voice_notes_enabled,voice_notes_enabled),
 restrict_room_creation=coalesce(:restrict_room_creation,restrict_room_creation),
 restrict_custom_emoji_to_administrators=coalesce(:restrict_custom_emoji_to_administrators,restrict_custom_emoji_to_administrators)
WHERE id=1
 AND EXISTS(SELECT 1 FROM users WHERE id=:user AND role='administrator' AND status='active');

-- name: upsertStyles :execrows
-- params: version string, css string, user int64
INSERT INTO custom_styles(account_id,version,css)
 SELECT 1,:version,:css FROM users WHERE id=:user AND role='administrator' AND status='active'
 ON CONFLICT(account_id) DO UPDATE SET version=excluded.version,css=excluded.css;

-- name: readStyles :one
-- result: css string
SELECT coalesce((SELECT css FROM custom_styles WHERE account_id=1),'') AS css;

-- name: upsertLogo :execrows
-- params: version string, large []byte, small []byte, actor int64
INSERT INTO logos(account_id,version,large,small)
 SELECT 1,:version,:large,:small WHERE EXISTS(SELECT 1 FROM users WHERE id=:actor AND status='active' AND role='administrator')
 ON CONFLICT(account_id) DO UPDATE SET version=excluded.version,large=excluded.large,small=excluded.small;

-- name: changeInvitation :execrows
-- params: code string, user int64
UPDATE invitations SET code=:code WHERE account_id=1
 AND EXISTS(SELECT 1 FROM users WHERE id=:user AND status='active' AND role='administrator');

-- name: createSession :one
-- params: digest string, expires int64, user int64, email *string, password string, address string, agent string, active int64
-- result: user_id int64
INSERT INTO sessions(user_id,token_digest,expires_at,ip_address,user_agent,last_active_at)
 SELECT id,:digest,:expires,:address,:agent,:active FROM users WHERE id=:user AND email_address IS :email AND password_digest=:password AND status='active' AND role<>'bot'
 RETURNING user_id;

-- name: markSessionActive :exec
-- params: active int64, address string, agent string, digest string, last int64
UPDATE sessions SET last_active_at=:active,ip_address=:address,user_agent=:agent
 WHERE token_digest=:digest AND last_active_at=:last AND expires_at>unixepoch()
 AND EXISTS (SELECT 1 FROM users WHERE id=sessions.user_id AND status='active' AND role<>'bot');

-- name: deleteSession :one
-- params: digest string
-- result: user_id int64
DELETE FROM sessions WHERE token_digest=:digest RETURNING user_id;

-- name: emojiAllowed :one
-- params: actor int64
-- result: allowed bool
SELECT EXISTS (SELECT 1 FROM users
 WHERE id=:actor AND status='active' AND role<>'bot'
 AND (role='administrator' OR NOT restrict_custom_emoji_to_administrators))
 AS allowed FROM accounts WHERE id=1;

-- name: activeBotToken :one
-- params: user int64
-- result: token string
SELECT token FROM bot_credentials JOIN users ON users.id=user_id
 WHERE user_id=:user AND role='bot' AND status='active';

-- name: upsertPushDevice :exec
-- params: user int64, endpoint string, key string, auth string, agent string, now int64
INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 VALUES(:user,:endpoint,:key,:auth,:agent,:now,:now) ON CONFLICT(user_id,endpoint,p256dh_key,auth_key)
 DO UPDATE SET updated_at=max(push_subscriptions.updated_at+1,excluded.updated_at);

-- name: upsertAvatar :exec
-- params: user int64, data []byte
INSERT INTO avatars(user_id,data,version) VALUES(:user,:data,random())
 ON CONFLICT(user_id) DO UPDATE SET data=excluded.data,version=excluded.version;

-- name: insertSearch :execrows
-- params: query string, user int64
INSERT OR REPLACE INTO searches(user_id,query)
 SELECT id,:query FROM users WHERE id=:user AND status='active' AND role<>'bot';

-- name: lastMessageID :one
-- params: user int64
-- result: last_id int64
SELECT coalesce(max(id),0) AS last_id FROM messages WHERE creator_id=:user;

-- name: revokeUserSessions :many
-- params: user int64
-- result: ip_address string
DELETE FROM sessions WHERE user_id=:user RETURNING ip_address;

-- name: banAddresses :exec
-- params: user int64, addresses []string
INSERT INTO bans(user_id,ip_address)
 SELECT :user,value FROM json_each(:addresses) WHERE value<>''
 ON CONFLICT DO NOTHING;

-- name: leaveSharedRooms :exec
-- params: user int64
DELETE FROM memberships WHERE user_id=:user AND EXISTS
 (SELECT 1 FROM shared_rooms WHERE id=memberships.room_id);

-- name: transferCredentials :one
-- params: actor int64, target int64
-- result: secret []byte, password_digest string
SELECT k.secret,u.password_digest FROM users u
 JOIN users viewer ON viewer.id=:actor AND viewer.status='active'
 JOIN mention_keys k ON k.account_id=1
 WHERE u.id=:target AND u.status='active' AND u.role<>'bot'
 AND (viewer.id=u.id OR viewer.role='administrator');

-- name: accountSettings :one
-- params: administrator bool, user int64
-- into: AccountDetails
SELECT a.name, i.code AS join_code, :administrator AND u.role='administrator' AS admin,
       a.voice_notes_enabled, a.verify_email_addresses, a.restrict_room_creation,
       a.restrict_custom_emoji_to_administrators AS restrict_emoji
FROM accounts a JOIN invitations i ON i.account_id=a.id
JOIN users u ON u.id=:user AND u.status='active' WHERE a.id=1;

-- name: signInPage :one
-- result: name string, logo_version string, styles_version string, has_users bool
SELECT coalesce((SELECT name FROM accounts WHERE id=1),'') AS name,
       coalesce((SELECT version FROM logos WHERE account_id=1),'') AS logo_version,
       coalesce((SELECT version FROM custom_styles WHERE account_id=1),'') AS styles_version,
       EXISTS(SELECT 1 FROM users) AS has_users;

-- name: joinPage :one
-- params: code string
-- result: name string, verify_email_addresses bool, logo_version string, styles_version string
SELECT a.name, a.verify_email_addresses,
       coalesce((SELECT version FROM logos WHERE account_id=1),'') AS logo_version,
       coalesce((SELECT version FROM custom_styles WHERE account_id=1),'') AS styles_version
FROM accounts a JOIN invitations i ON i.account_id=a.id WHERE a.id=1 AND i.code=:code;

-- name: invitationPolicy :one
-- params: code string
-- result: verify_email_addresses bool
SELECT a.verify_email_addresses FROM accounts a JOIN invitations i ON i.account_id=a.id
WHERE a.id=1 AND i.code=:code;

-- name: verificationAccount :one
-- params: address string, code string
-- result: name string, logo_version string, member *string
SELECT a.name, coalesce((SELECT version FROM logos WHERE account_id=1),'') AS logo_version,
       (SELECT name FROM users WHERE email_address=:address AND status='active' AND role<>'bot') AS member
FROM accounts a JOIN invitations i ON i.account_id=a.id
WHERE a.id=1 AND i.code=:code AND a.verify_email_addresses;

-- name: sessionViewer :one
-- params: digest string, now int64
-- result: user_id int64, name string, administrator bool, can_create_rooms bool, logo_version string, styles_version string, last_active_at int64
SELECT s.user_id, u.name, u.role='administrator' AS administrator,
       u.role='administrator' OR EXISTS (SELECT 1 FROM accounts WHERE id=1 AND NOT restrict_room_creation) AS can_create_rooms,
       coalesce((SELECT version FROM logos WHERE account_id=1),'') AS logo_version,
       coalesce((SELECT version FROM custom_styles WHERE account_id=1),'') AS styles_version,
       s.last_active_at
FROM sessions s JOIN users u ON u.id=s.user_id
WHERE s.token_digest=:digest AND s.expires_at>:now AND u.status='active' AND u.role<>'bot';

-- name: sessionOwner :one
-- params: digest string, now int64
-- result: user_id int64
SELECT s.user_id FROM sessions s JOIN users u ON u.id=s.user_id
WHERE s.token_digest=:digest AND s.expires_at>:now AND u.status='active' AND u.role<>'bot';

-- name: sessionMember :one
-- params: digest string, now int64, room int64
-- result: user_id int64, name string, access_id *string
SELECT s.user_id, u.name,
       (SELECT access_id FROM memberships WHERE user_id=s.user_id AND room_id=:room) AS access_id
FROM sessions s JOIN users u ON u.id=s.user_id
WHERE s.token_digest=:digest AND s.expires_at>:now AND u.status='active' AND u.role<>'bot';

-- name: sessionMatches :one
-- params: digest string, now int64, user int64, email *string, password string
-- result: matches bool
SELECT s.user_id=:user AND u.email_address IS :email AND u.password_digest=:password AS matches
FROM sessions s JOIN users u ON u.id=s.user_id
WHERE s.token_digest=:digest AND s.expires_at>:now AND u.status='active' AND u.role<>'bot';

-- name: roomCreationAllowed :one
-- params: user int64
-- result: allowed bool
SELECT role='administrator' OR EXISTS (SELECT 1 FROM accounts WHERE id=1 AND NOT restrict_room_creation) AS allowed
FROM users WHERE id=:user AND status='active' AND role<>'bot';

-- name: readPortrait :one
-- params: user int64
-- into: Portrait
SELECT u.id,u.name,u.role='bot' AS bot,a.data
FROM users u LEFT JOIN avatars a ON a.user_id=u.id WHERE u.id=:user;

-- name: readProfile :one
-- params: user int64
-- result: name string, email string, bio string, secret []byte, version *int64
SELECT u.name,coalesce(u.email_address,'') AS email,u.bio,
       (SELECT secret FROM mention_keys WHERE account_id=1) AS secret,
       (SELECT version FROM avatars WHERE user_id=u.id) AS version
FROM users u WHERE u.id=:user AND u.status='active';

-- name: pendingAvatars :each
-- params: ids []string, prefix string
-- result: source_id string, key string, user_id int64
SELECT source.value AS source_id,o.key,u.id AS user_id FROM json_each(:ids) source
CROSS JOIN import_origins o ON o.key=:prefix||source.value
JOIN users u ON u.id=o.user_id
WHERE u.password_digest='' AND u.role<>'bot'
AND NOT EXISTS (SELECT 1 FROM avatars WHERE user_id=u.id) ORDER BY o.key;

-- name: attachAvatar :exec
-- params: image []byte, key string, user int64
INSERT INTO avatars(user_id,data,version)
SELECT u.id,:image,random() FROM import_origins o JOIN users u ON u.id=o.user_id
WHERE u.password_digest='' AND u.role<>'bot'
AND NOT EXISTS (SELECT 1 FROM avatars WHERE user_id=u.id)
AND o.key=:key AND u.id=:user;

-- name: botDirectory :each
-- params: actor int64
-- result: id int64, name string, token string, secret []byte, version *int64, room_id int64, room_name string
SELECT u.id,u.name,b.token,
       (SELECT secret FROM mention_keys WHERE account_id=1) AS secret,
       (SELECT version FROM avatars WHERE user_id=u.id) AS version,
       coalesce(r.id,0) AS room_id,coalesce(r.name,'') AS room_name
FROM users u JOIN bot_credentials b ON b.user_id=u.id
LEFT JOIN memberships m ON m.user_id=u.id LEFT JOIN shared_rooms r ON r.id=m.room_id
WHERE u.status='active' AND u.role='bot'
AND EXISTS(SELECT 1 FROM users WHERE id=:actor AND role='administrator' AND status='active')
ORDER BY lower(u.name),u.id,lower(r.name),r.id;

-- name: botForEdit :one
-- params: actor int64, id int64
-- result: name string, webhook_url string, secret []byte, version *int64
SELECT u.name,b.webhook_url,
       (SELECT secret FROM mention_keys WHERE account_id=1) AS secret,
       (SELECT version FROM avatars WHERE user_id=u.id) AS version
FROM users u JOIN bot_credentials b ON b.user_id=u.id
WHERE u.id=:id AND u.status='active' AND u.role='bot'
AND EXISTS(SELECT 1 FROM users WHERE id=:actor AND role='administrator' AND status='active');

-- name: directoryPage :each
-- params: admin bool, viewer int64, size int64, offset int64, admins bool
-- result: id int64, name string, banned bool, admin bool, manage bool, secret []byte, version *int64
WITH visible AS (
 SELECT u.id,u.name,u.role,u.status='banned' AS banned,
        viewer.admin AND viewer.id<>u.id AND u.status='active' AS manage
 FROM users u JOIN (
   SELECT id, :admin AND role='administrator' AS admin FROM users WHERE id=:viewer AND status='active'
 ) viewer ON true
 WHERE u.role<>'bot' AND (u.status='active' OR (u.status='banned' AND viewer.admin))
), members AS (
 SELECT * FROM visible WHERE role='member' ORDER BY lower(name),id LIMIT :size OFFSET :offset
)
SELECT u.id,u.name,banned,role='administrator' AS admin,manage,
       (SELECT secret FROM mention_keys WHERE account_id=1) AS secret,
       (SELECT version FROM avatars WHERE user_id=u.id) AS version
FROM (
 SELECT * FROM visible WHERE role='administrator' AND :admins
 UNION ALL SELECT * FROM members
) u ORDER BY role,lower(name),u.id;

-- name: directoryPerson :one
-- params: admin bool, viewer int64, user int64
-- result: id int64, name string, bot bool, departed bool, banned bool, admin bool, self bool, bio string, email string, secret []byte, version *int64
SELECT u.id,u.name,u.role='bot' AS bot,u.status='deactivated' AS departed,u.status='banned' AS banned,
       viewer.admin, u.id=viewer.id AS self,
       CASE WHEN u.role<>'bot' AND u.status<>'deactivated' THEN u.bio ELSE '' END AS bio,
       CASE WHEN viewer.admin AND u.role<>'bot' AND u.status<>'deactivated' THEN coalesce(u.email_address,'') ELSE '' END AS email,
       (SELECT secret FROM mention_keys WHERE account_id=1) AS secret,
       (SELECT version FROM avatars WHERE user_id=u.id) AS version
FROM users u JOIN (
 SELECT id, :admin AND role='administrator' AS admin FROM users WHERE id=:viewer AND status='active'
) viewer ON true
WHERE u.id=:user AND (u.status IN ('active','deactivated') OR (u.status='banned' AND viewer.admin AND u.role<>'bot'));
