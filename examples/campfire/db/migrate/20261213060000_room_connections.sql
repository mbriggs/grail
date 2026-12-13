-- Each channel owns one renewable lease. A server crash must not leave
-- permanent presence, and closing one tab must not affect another.
CREATE UNLOGGED TABLE room_connections (
    id text PRIMARY KEY,
    membership_id bigint NOT NULL REFERENCES memberships ON DELETE CASCADE,
    session_id bigint NOT NULL REFERENCES sessions ON DELETE CASCADE,
    activity text NOT NULL CHECK (activity IN ('present','typing')),
    expires_at timestamptz NOT NULL
);
CREATE INDEX room_connections_by_member ON room_connections(membership_id, activity, expires_at);
CREATE INDEX room_connections_by_session ON room_connections(session_id);
CREATE INDEX room_connections_expiry ON room_connections(expires_at);

---- create above / drop below ----

DROP TABLE room_connections;
