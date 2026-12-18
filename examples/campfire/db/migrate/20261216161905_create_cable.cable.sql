-- From cable (1)
CREATE TABLE grail_cable_topics (
    topic TEXT PRIMARY KEY,
    position INTEGER NOT NULL
) STRICT, WITHOUT ROWID;
CREATE TABLE grail_cable_messages (
    topic TEXT NOT NULL,
    position INTEGER NOT NULL,
    payload BLOB NOT NULL,
    created_at REAL NOT NULL DEFAULT (unixepoch('subsec')),
    PRIMARY KEY (topic, position)
) STRICT, WITHOUT ROWID;
CREATE INDEX grail_cable_expiry ON grail_cable_messages(created_at);
CREATE TRIGGER grail_cable_advance AFTER INSERT ON grail_cable_messages
BEGIN
    INSERT INTO grail_cable_topics(topic,position) VALUES(NEW.topic,NEW.position)
    ON CONFLICT(topic) DO UPDATE SET position=excluded.position;
END;

---- create above / drop below ----

DROP TABLE grail_cable_messages;
DROP TABLE grail_cable_topics;
