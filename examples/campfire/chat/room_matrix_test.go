package chat_test

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
)

// User 1 is the administrator, 2 created the room and 3 is an ordinary
// member. Bits 0..2 represent membership independently of the SQL queries.
// Include missing creators, stale open memberships and administrators
// outside the room. Target 0 requests an open room.
func TestRoomMatrix(t *testing.T) {
	t.Parallel()
	db := testapp.Database(t)
	if _, err := accounts.SetUp(t.Context(), sqlite.Wrap(db), accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "INSERT INTO users(name,email_address,password_digest) VALUES('B','b@example.com','b'),('C','c@example.com','c')"); err != nil {
		t.Fatal(err)
	}
	run := testcases.Expect(t, 3*7*3*8)
	for _, kind := range []string{chat.Open, chat.Closed, chat.Direct} {
		for start := 1; start <= 7; start++ {
			for actor := 1; actor <= 3; actor++ {
				for target := 0; target <= 7; target++ {
					run(fmt.Sprintf("%s/%03b/user%d/%03b", kind, start, actor, target), func(t *testing.T) {
						checkRoomChange(t, db, kind, start, actor, target)
					})
				}
			}
		}
	}
}

func checkRoomChange(t *testing.T, db *sql.DB, kind string, start, actor, target int) {
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE rooms SET type=?,creator_id=2 WHERE id=1", kind)
	exec("DELETE FROM memberships")
	change := chat.RoomChange{Name: "new", Type: chat.Closed}
	if target == 0 {
		change.Type = chat.Open
	}
	for i := 1; i <= 3; i++ {
		bit := 1 << (i - 1)
		if start&bit != 0 {
			exec("INSERT INTO memberships(room_id,user_id) VALUES(1,?)", i)
		}
		if target&bit != 0 {
			change.Users = append(change.Users, int64(i))
		}
	}

	var wantErr error
	wantType, want := kind, start
	switch {
	case kind == chat.Direct || start&(1<<(actor-1)) == 0:
		wantErr = sql.ErrNoRows
	case actor == 3:
		wantErr = accounts.ErrForbidden
	case target == 0 && kind == chat.Open:
		// Renaming an open room preserves even an incomplete membership.
	case target == 0:
		wantType, want = chat.Open, 7
	default:
		wantType, want = chat.Closed, target
	}
	before := roomHeads(t, db)
	_, err := change.Save(t.Context(), events.Store{DB: sqlite.Wrap(db)}, int64(actor), 1)
	var got int
	var gotType string
	if e := db.QueryRowContext(t.Context(), `SELECT r.type,coalesce(sum(1<<(user_id-1)),0)
 FROM rooms r LEFT JOIN memberships m ON r.id=m.room_id WHERE r.id=1 GROUP BY r.id`).Scan(&gotType, &got); e != nil {
		t.Fatal(e)
	}
	if !errors.Is(err, wantErr) || got != want || gotType != wantType {
		t.Fatalf("got %03b %s %v, want %03b %s %v", got, gotType, err, want, wantType, wantErr)
	}
	expected := before
	if wantErr == nil {
		for i := range expected {
			if (start|want)&(1<<i) != 0 {
				expected[i].refresh++
			}
			if (start&^want)&(1<<i) != 0 {
				expected[i].disconnect++
			}
		}
	}
	if after := roomHeads(t, db); after != expected {
		t.Fatalf("delivery positions %+v, want %+v (before %+v)", after, expected, before)
	}
}

type roomDelivery struct{ refresh, disconnect int64 }

func roomHeads(t *testing.T, db *sql.DB) [3]roomDelivery {
	t.Helper()
	log := cable.Log{DB: sqlite.Wrap(db)}
	head := func(topic string) int64 {
		pos, err := log.Head(t.Context(), topic)
		if err != nil {
			t.Fatal(err)
		}
		return pos
	}
	var heads [3]roomDelivery
	for i := range heads {
		user := int64(i + 1)
		command, err := accounts.RemoteUser(user).DisconnectCommand(true)
		if err != nil {
			t.Fatal(err)
		}
		heads[i] = roomDelivery{head(chat.DirectoryTopic(user)), head(command.Topic)}
	}
	return heads
}
