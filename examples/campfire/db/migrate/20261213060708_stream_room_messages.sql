-- Retain an ordered reference to each change, never the chat body or file.
CREATE FUNCTION stream_room_message() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    action text;
BEGIN
    IF TG_OP = 'DELETE' OR (TG_OP = 'UPDATE' AND OLD.room_id <> NEW.room_id) THEN
        PERFORM grail_cable.broadcast('messages:' || OLD.room_id,
            convert_to(json_build_object('action','remove','id',OLD.id)::text,'UTF8'));
    END IF;
    IF TG_OP <> 'DELETE' THEN
        action := CASE
            WHEN TG_OP = 'INSERT' OR OLD.room_id <> NEW.room_id THEN 'append'
            WHEN OLD.created_at <> NEW.created_at OR OLD.id <> NEW.id THEN 'refresh'
            ELSE 'replace'
        END;
        PERFORM grail_cable.broadcast('messages:' || NEW.room_id,
            convert_to(json_build_object('action',action,'id',NEW.id)::text,'UTF8'));
    END IF;
    RETURN NULL;
END;
$$;
CREATE TRIGGER track_message_stream AFTER INSERT OR UPDATE OR DELETE ON messages
    FOR EACH ROW EXECUTE FUNCTION stream_room_message();

-- Membership changes require a fresh sidebar. Unread markers have their own streams.
CREATE FUNCTION notify_room_list() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP <> 'INSERT' THEN
        PERFORM pg_notify('grail_cable', 'rooms:' || OLD.user_id);
    END IF;
    IF TG_OP <> 'DELETE' THEN
        PERFORM pg_notify('grail_cable', 'rooms:' || NEW.user_id);
    END IF;
    RETURN NULL;
END;
$$;
CREATE TRIGGER notify_room_list AFTER INSERT OR DELETE OR UPDATE OF user_id,room_id ON memberships
    FOR EACH ROW EXECUTE FUNCTION notify_room_list();

---- create above / drop below ----

DROP TRIGGER notify_room_list ON memberships;
DROP FUNCTION notify_room_list();
DROP TRIGGER track_message_stream ON messages;
DROP FUNCTION stream_room_message();
