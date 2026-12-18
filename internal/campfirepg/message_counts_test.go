package main

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate"
)

const counterRooms = `
INSERT INTO users(name,email_address,password_digest) VALUES('Ada','user@example.invalid','x');
INSERT INTO rooms(name,creator_id,kind) VALUES('One',1,'open'),('Two',1,'open');`

func checkRoomCounts(t *testing.T, db *pgxpool.Pool) {
	t.Helper()
	var installed, correct bool
	check(t, db.QueryRow(t.Context(), `SELECT public.room_counter_installed(),
		NOT EXISTS (SELECT FROM rooms r WHERE r.messages_count <>
			(SELECT count(*) FROM messages WHERE room_id = r.id))`).Scan(&installed, &correct))
	if !installed || !correct {
		t.Fatalf("counter installed=%v correct=%v", installed, correct)
	}
}

func TestRoomMessageCountRepair(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx := t.Context()
	exec := func(sql string) {
		t.Helper()
		_, err := db.Exec(ctx, sql)
		check(t, err)
	}
	ensure := func(force bool, want int64) {
		t.Helper()
		got, err := chat.EnsureMessageCounts(ctx, db, force)
		check(t, err)
		if got != want {
			t.Fatalf("corrected %d rooms, want %d", got, want)
		}
	}

	exec(counterRooms + `
		INSERT INTO messages(room_id,creator_id,body) SELECT 1,1,'hello' FROM generate_series(1,3);
		UPDATE rooms SET messages_count=42, updated_at='2000-01-01'`)
	ensure(false, 0)
	ensure(true, 2)
	checkRoomCounts(t, db)
	ensure(true, 0)
	var untouched bool
	check(t, db.QueryRow(ctx, "SELECT bool_and(updated_at='2000-01-01') FROM rooms").Scan(&untouched))
	if !untouched {
		t.Fatal("recount changed room activity timestamps")
	}

	exec("DROP FUNCTION touch_message_room() CASCADE; UPDATE messages SET room_id=2")
	tx, err := db.Begin(ctx)
	check(t, err)
	defer tx.Rollback(context.Background())
	var fixed int64
	check(t, tx.QueryRow(ctx, "SELECT public.ensure_room_message_counts(false)").Scan(&fixed))
	if fixed != 2 {
		t.Fatalf("repair corrected %d rooms", fixed)
	}
	check(t, tx.Rollback(ctx))
	ensure(false, 2)
	checkRoomCounts(t, db)

	for _, broken := range []string{
		"ALTER TABLE messages DISABLE TRIGGER touch_message_room",
		"ALTER TABLE messages ENABLE REPLICA TRIGGER touch_message_room",
		"CREATE OR REPLACE TRIGGER touch_message_room AFTER INSERT ON messages FOR EACH ROW EXECUTE FUNCTION touch_message_room()",
	} {
		exec(broken + "; UPDATE messages SET room_id=3-room_id")
		ensure(false, 2)
		checkRoomCounts(t, db)
	}
	exec("UPDATE messages SET room_id=2; UPDATE messages SET body='edited'")
	checkRoomCounts(t, db)
	exec("DELETE FROM messages")
	checkRoomCounts(t, db)
}

func TestRoomMessageCountConcurrentRecovery(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err := db.Exec(ctx, counterRooms+"DROP TRIGGER touch_message_room ON messages")
	check(t, err)
	tx, err := db.Begin(ctx)
	check(t, err)
	defer tx.Rollback(context.Background())
	const insert = "INSERT INTO messages(room_id,creator_id,body) VALUES(1,1,'hello')"
	_, err = tx.Exec(ctx, insert)
	check(t, err)
	short, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stop()
	if _, err := chat.EnsureMessageCounts(short, db, false); err == nil || short.Err() == nil {
		t.Fatalf("repair under a writer lock returned %v, want timeout", err)
	}

	type result struct {
		fixed int64
		err   error
	}
	results := make(chan result, 8)
	for range 4 {
		go func() {
			n, err := chat.EnsureMessageCounts(ctx, db, false)
			results <- result{n, err}
		}()
		go func() {
			_, err := db.Exec(ctx, insert)
			results <- result{0, err}
		}()
	}
	check(t, tx.Commit(ctx))
	var total int64
	for range 8 {
		r := <-results
		check(t, r.err)
		total += r.fixed
	}
	if total != 1 {
		t.Fatalf("corrected %d rooms across concurrent repairs, want 1", total)
	}
	checkRoomCounts(t, db)
}

func TestRoomMessageCountSchemaRestore(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := database(t)
	path := filepath.Join(t.TempDir(), "schema.sql")
	src := migrate.Runner{URL: db.Config().ConnConfig.ConnString(), Environment: "test"}
	check(t, src.Dump(ctx, path))
	restored := testdb.Postgres(t)
	dst := migrate.Runner{URL: restored.Config().ConnConfig.ConnString(), Environment: "test"}
	check(t, dst.Load(ctx, path))
	checkRoomCounts(t, restored)
	_, err := restored.Exec(ctx, counterRooms+`
		DROP TRIGGER touch_message_room ON messages;
		INSERT INTO messages(room_id,creator_id,body) VALUES(1,1,'hello')`)
	check(t, err)
	_, err = chat.EnsureMessageCounts(ctx, restored, false)
	check(t, err)
	checkRoomCounts(t, restored)
}

func TestRoomMessageCountSingle(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err := db.Exec(ctx, counterRooms+"UPDATE rooms SET messages_count=42")
	check(t, err)

	tx, err := db.Begin(ctx)
	check(t, err)
	defer tx.Rollback(context.Background())
	_, err = tx.Exec(ctx, "INSERT INTO messages(room_id,creator_id,body) VALUES(1,1,'pending')")
	check(t, err)
	short, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stop()
	if _, err := chat.RecountRoom(short, db, 1); err == nil || short.Err() == nil {
		t.Fatalf("recount did not wait for the active writer: %v", err)
	}
	// Repairing another room does not require the writer to release room 1.
	count, err := chat.RecountRoom(ctx, db, 2)
	check(t, err)
	if count != 0 {
		t.Fatal(count)
	}
	room, err := chat.Rooms.Find(ctx, tx, 1)
	check(t, err)
	if room.MessagesCount != 43 {
		t.Fatal(room.MessagesCount)
	}
	type result struct {
		count int64
		err   error
	}
	done := make(chan result, 1)
	go func() {
		n, err := chat.RecountRoom(ctx, db, 1)
		done <- result{n, err}
	}()
	// The repair must take a fresh snapshot after waiting for this writer.
	for {
		var blocked bool
		check(t, tx.QueryRow(ctx, `SELECT EXISTS (
			SELECT FROM pg_locks WHERE NOT granted
			AND pg_backend_pid() = ANY(pg_blocking_pids(pid))
		)`).Scan(&blocked))
		if blocked {
			break
		}
		select {
		case r := <-done:
			t.Fatalf("repair finished before writer commit: %+v", r)
		case <-time.After(10 * time.Millisecond):
		}
	}
	check(t, tx.Commit(ctx))
	r := <-done
	check(t, r.err)
	if r.count != 1 {
		t.Fatal(r.count)
	}
	checkRoomCounts(t, db)
	_, err = db.Exec(ctx, "ALTER TABLE messages DISABLE TRIGGER touch_message_room")
	check(t, err)
	if _, err := chat.RecountRoom(ctx, db, 1); err == nil {
		t.Fatal("single-room repair assumed a working trigger")
	}
}

func TestRoomRecountCommand(t *testing.T) {
	t.Parallel()
	db := database(t)
	env := map[string]string{
		"DATABASE_URL":    db.Config().ConnString(),
		"CAMPFIRE_ORIGIN": "",
	}
	var out bytes.Buffer
	runWith := func(args []string) error { return runEnv(args, func(k string) string { return env[k] }, &out) }
	_, err := db.Exec(t.Context(), counterRooms+" UPDATE rooms SET messages_count=42")
	check(t, err)
	if err := runWith([]string{"rooms:recount", "0"}); err == nil {
		t.Fatal("accepted invalid room")
	}
	check(t, runWith([]string{"rooms:recount", "1"}))
	var first, second int
	check(t, db.QueryRow(t.Context(), "SELECT (SELECT messages_count FROM rooms WHERE id=1), (SELECT messages_count FROM rooms WHERE id=2)").Scan(&first, &second))
	if first != 0 || second != 42 {
		t.Fatal(first, second)
	}
	check(t, runWith([]string{"rooms:recount"}))
	if got := out.String(); got != "Room 1 message count = 0\nRooms corrected = 1\n" {
		t.Fatal(got)
	}
	checkRoomCounts(t, db)
}
