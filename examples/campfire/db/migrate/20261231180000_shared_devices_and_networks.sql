-- One browser has one endpoint. Keep it for whoever registered it last.
DELETE FROM push_subscriptions WHERE EXISTS (
    SELECT 1 FROM push_subscriptions later
    WHERE later.endpoint = push_subscriptions.endpoint AND later.user_id <> push_subscriptions.user_id
      AND (later.updated_at, later.id) > (push_subscriptions.updated_at, push_subscriptions.id)
);
CREATE INDEX push_subscriptions_endpoint ON push_subscriptions(endpoint);

-- A ban on an IPv6 address now covers its /64 network, written as Go writes it. Expand ::,
-- take the first four groups and drop the zeros at their end. There is no way back, since
-- the single addresses are gone and earlier code wouldn't match a network.
WITH RECURSIVE split(user_id, taken, head, rest) AS (
    SELECT user_id, 0, '', CASE WHEN ip_address LIKE '::%'
        THEN substr('0:0:0:0:0:0:0:', 1, 2 * (9 - length(ip_address) + length(replace(ip_address, ':', '')))) || substr(ip_address, 3)
        ELSE replace(ip_address, '::', ':' || substr('0:0:0:0:0:0:0:', 1, 2 * (8 - length(ip_address) + length(replace(ip_address, ':', '')))))
        END || ':'
    FROM bans WHERE ip_address LIKE '%:%' AND ip_address NOT LIKE '%/%'
    UNION ALL
    SELECT user_id, taken + 1, head || substr(rest, 1, instr(rest, ':')), substr(rest, instr(rest, ':') + 1)
    FROM split WHERE taken < 4
)
INSERT OR IGNORE INTO bans(user_id, ip_address)
SELECT user_id, CASE
    WHEN head = '0:0:0:0:' THEN ':'
    WHEN head LIKE '%:0:0:0:' THEN substr(head, 1, length(head) - 6)
    WHEN head LIKE '%:0:0:' THEN substr(head, 1, length(head) - 4)
    WHEN head LIKE '%:0:' THEN substr(head, 1, length(head) - 2)
    ELSE head END || ':/64'
FROM split WHERE taken = 4;
DELETE FROM bans WHERE ip_address LIKE '%:%' AND ip_address NOT LIKE '%/%';
