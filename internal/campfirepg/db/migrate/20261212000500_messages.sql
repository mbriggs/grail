ALTER TABLE rooms ADD COLUMN messages_count bigint NOT NULL DEFAULT 0;
ALTER TABLE memberships ADD COLUMN unread_at timestamptz;

CREATE TABLE messages (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    room_id bigint NOT NULL REFERENCES rooms ON DELETE CASCADE,
    creator_id bigint NOT NULL REFERENCES users,
    body text NOT NULL CHECK (btrim(body) <> ''),
    client_message_id text NOT NULL DEFAULT gen_random_uuid()::text,
    search_document tsvector GENERATED ALWAYS AS (to_tsvector('simple', body)) STORED,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX messages_by_room ON messages(room_id, created_at, id);
CREATE INDEX messages_search ON messages USING gin(search_document);

-- Keep counters correct for bulk SQL too. NOTIFY is delivered only on commit.
CREATE FUNCTION touch_message_room() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' OR (TG_OP = 'UPDATE' AND OLD.room_id <> NEW.room_id) THEN
        UPDATE rooms SET messages_count = messages_count - 1, updated_at = clock_timestamp()
        WHERE id = OLD.room_id;
        PERFORM pg_notify('grail_cable', 'room:' || OLD.room_id);
    END IF;
    IF TG_OP <> 'DELETE' THEN
        UPDATE rooms SET updated_at = clock_timestamp(), messages_count = messages_count +
            CASE WHEN TG_OP = 'INSERT' OR OLD.room_id <> NEW.room_id THEN 1 ELSE 0 END
        WHERE id = NEW.room_id;
        PERFORM pg_notify('grail_cable', 'room:' || NEW.room_id);
    END IF;
    RETURN NULL;
END;
$$;
CREATE TRIGGER touch_message_room AFTER INSERT OR UPDATE OR DELETE ON messages
    FOR EACH ROW EXECUTE FUNCTION touch_message_room();

CREATE FUNCTION notify_membership() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('grail_cable', 'user:' || coalesce(NEW.user_id, OLD.user_id));
    RETURN NULL;
END;
$$;
CREATE TRIGGER notify_membership AFTER INSERT OR DELETE OR UPDATE OF unread_at ON memberships
    FOR EACH ROW EXECUTE FUNCTION notify_membership();

---- create above / drop below ----

DROP TRIGGER notify_membership ON memberships;
DROP FUNCTION notify_membership();
DROP TABLE messages;
DROP FUNCTION touch_message_room();
ALTER TABLE memberships DROP COLUMN unread_at;
ALTER TABLE rooms DROP COLUMN messages_count;
