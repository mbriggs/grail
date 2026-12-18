DROP VIEW chat_directory;
CREATE VIEW chat_directory AS
SELECT u.id, u.name, a.version AS avatar_version, u.bio
FROM users u LEFT JOIN avatars a ON a.user_id = u.id
WHERE u.status = 'active';

---- create above / drop below ----

DROP VIEW chat_directory;
CREATE VIEW chat_directory AS
SELECT u.id, u.name, a.version AS avatar_version
FROM users u LEFT JOIN avatars a ON a.user_id = u.id
WHERE u.status = 'active';
