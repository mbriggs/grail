-- Only the delivery ID goes into the job. Removing a pending delivery
-- cancels both a queued request and a reply already in flight.
CREATE TABLE webhook_deliveries (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    room_id INTEGER NOT NULL,
    bot_id INTEGER NOT NULL REFERENCES bot_credentials(user_id) ON DELETE CASCADE,
    FOREIGN KEY (room_id,bot_id) REFERENCES memberships(room_id,user_id) ON DELETE CASCADE,
    UNIQUE (message_id,bot_id)
);
CREATE INDEX webhook_bot ON webhook_deliveries(bot_id,room_id);

CREATE TRIGGER cancel_bot_deliveries AFTER UPDATE OF token,webhook_url ON bot_credentials
WHEN OLD.token <> NEW.token OR OLD.webhook_url <> NEW.webhook_url
BEGIN
    DELETE FROM webhook_deliveries WHERE bot_id=OLD.user_id;
END;

CREATE TRIGGER cancel_edited_deliveries AFTER UPDATE OF body,room_id ON messages
WHEN OLD.body <> NEW.body OR OLD.room_id <> NEW.room_id
BEGIN
    DELETE FROM webhook_deliveries WHERE message_id=OLD.id;
END;

CREATE TRIGGER cancel_file_deliveries AFTER DELETE ON message_files
BEGIN
    DELETE FROM webhook_deliveries WHERE message_id=OLD.message_id;
END;

---- create above / drop below ----

DROP TRIGGER cancel_file_deliveries;
DROP TRIGGER cancel_edited_deliveries;
DROP TRIGGER cancel_bot_deliveries;
DROP TABLE webhook_deliveries;
