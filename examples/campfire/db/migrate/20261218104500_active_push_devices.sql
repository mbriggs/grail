-- A ban suspends delivery while preserving the registration for an unban.
CREATE VIEW active_push_devices AS
SELECT p.id, p.user_id, p.endpoint, p.p256dh_key, p.auth_key, p.updated_at
FROM push_subscriptions p JOIN users u ON u.id = p.user_id
WHERE u.status = 'active';

---- create above / drop below ----

DROP VIEW active_push_devices;
