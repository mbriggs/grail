-- The normal path only reads the catalog. tgtype 29 is a row-level AFTER
-- trigger (1) for INSERT (4), DELETE (8) and UPDATE (16), without a WHEN
-- clause or column filter. Replica-only triggers miss normal application writes.
CREATE FUNCTION public.room_counter_installed() RETURNS boolean
LANGUAGE sql STABLE SET search_path = pg_catalog AS $$
    SELECT EXISTS (
        SELECT FROM pg_trigger
        WHERE tgrelid = 'public.messages'::regclass
          AND tgname = 'touch_message_room'
          AND tgfoid = to_regprocedure('public.touch_message_room()')
          AND tgenabled IN ('O', 'A') AND tgtype = 29 AND NOT tgisinternal
          AND tgqual IS NULL AND tgattr = ''::int2vector AND tgnargs = 0
    )
$$;

-- NULL means no repair was needed. Otherwise return the number of drifted
-- rooms corrected. Run at READ COMMITTED to see commits before the locks.
CREATE FUNCTION public.ensure_room_message_counts(force_recount boolean) RETURNS bigint
LANGUAGE plpgsql SET search_path = pg_catalog AS $ensure$
DECLARE
    fixed bigint;
BEGIN
    IF NOT force_recount AND public.room_counter_installed() THEN
        RETURN NULL;
    END IF;
    IF current_setting('transaction_isolation') <> 'read committed' THEN
        RAISE EXCEPTION 'room counter repair requires READ COMMITTED';
    END IF;

    -- Room edits lock rooms first. Direct SQL can lock messages first.
    -- Retry the whole transaction on contention instead of holding one lock
    -- while waiting for the other. Plain SELECTs can continue.
    LOCK TABLE public.rooms, public.messages IN EXCLUSIVE MODE NOWAIT;

    IF NOT public.room_counter_installed() THEN
        IF to_regprocedure('public.touch_message_room()') IS NULL THEN
            CREATE FUNCTION public.touch_message_room() RETURNS trigger
            LANGUAGE plpgsql SET search_path = pg_catalog AS $trigger$
            BEGIN
                IF TG_OP = 'DELETE' OR (TG_OP = 'UPDATE' AND OLD.room_id <> NEW.room_id) THEN
                    UPDATE public.rooms SET messages_count = messages_count - 1, updated_at = clock_timestamp()
                    WHERE id = OLD.room_id;
                    PERFORM pg_notify('grail_cable', 'room:' || OLD.room_id);
                END IF;
                IF TG_OP <> 'DELETE' THEN
                    UPDATE public.rooms SET updated_at = clock_timestamp(), messages_count = messages_count +
                        CASE WHEN TG_OP = 'INSERT' OR OLD.room_id <> NEW.room_id THEN 1 ELSE 0 END
                    WHERE id = NEW.room_id;
                    PERFORM pg_notify('grail_cable', 'room:' || NEW.room_id);
                END IF;
                RETURN NULL;
            END;
            $trigger$;
        END IF;
        CREATE OR REPLACE TRIGGER touch_message_room AFTER INSERT OR UPDATE OR DELETE ON public.messages
            FOR EACH ROW EXECUTE FUNCTION public.touch_message_room();
        ALTER TABLE public.messages ENABLE TRIGGER touch_message_room;
    ELSIF NOT force_recount THEN
        RETURN NULL;
    END IF;

    WITH counts AS (
        SELECT r.id, count(m.room_id) AS total
        FROM public.rooms r LEFT JOIN public.messages m ON m.room_id = r.id
        GROUP BY r.id
    )
    UPDATE public.rooms r SET messages_count = counts.total
    FROM counts WHERE r.id = counts.id AND r.messages_count IS DISTINCT FROM counts.total;
    GET DIAGNOSTICS fixed = ROW_COUNT;
    RETURN fixed;
END;
$ensure$;

---- create above / drop below ----

DROP FUNCTION public.ensure_room_message_counts(boolean);
DROP FUNCTION public.room_counter_installed();
