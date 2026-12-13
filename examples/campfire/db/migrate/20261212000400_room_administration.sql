ALTER TABLE accounts ADD COLUMN restrict_room_creation_to_administrators boolean NOT NULL DEFAULT false;

-- A direct conversation's history must never become shared room history.
CREATE FUNCTION keep_direct_room_private() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.kind = 'direct' AND NEW.kind <> 'direct' THEN
        RAISE EXCEPTION 'direct rooms cannot change kind' USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER keep_direct_room_private BEFORE UPDATE OF kind ON rooms
    FOR EACH ROW EXECUTE FUNCTION keep_direct_room_private();

---- create above / drop below ----

DROP TRIGGER keep_direct_room_private ON rooms;
DROP FUNCTION keep_direct_room_private();
ALTER TABLE accounts DROP COLUMN restrict_room_creation_to_administrators;
