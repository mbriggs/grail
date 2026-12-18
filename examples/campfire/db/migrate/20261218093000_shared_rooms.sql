-- Account administration lists bot destinations and removes shared
-- memberships on deactivation. Direct conversations survive both operations.
CREATE VIEW shared_rooms AS
SELECT id, name FROM rooms WHERE type <> 'Rooms::Direct';

---- create above / drop below ----

DROP VIEW shared_rooms;
