-- From cable (1)
CREATE SCHEMA grail_cable;
CREATE TABLE grail_cable.topics (
    topic text COLLATE "C" PRIMARY KEY,
    position bigint NOT NULL
);
CREATE TABLE grail_cable.messages (
    topic text COLLATE "C" NOT NULL REFERENCES grail_cable.topics,
    position bigint NOT NULL,
    payload bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (topic, position)
);
CREATE INDEX cable_expiry ON grail_cable.messages(created_at);

---- create above / drop below ----

DROP TABLE grail_cable.messages, grail_cable.topics;
DROP SCHEMA grail_cable;
