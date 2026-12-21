package chat_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestRoomCleanup(t *testing.T) {
	ctx := t.Context()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	if _, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"}); err != nil {
		t.Fatal(err)
	}
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	rows := func(table string, want int) {
		t.Helper()
		var n int
		if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM "+table).Scan(&n); err != nil || n != want {
			t.Fatalf("%s: %d want %d: %v", table, n, want, err)
		}
	}
	exec(`INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at)
 VALUES(1,1,'a','a',1),(1,1,'b','b',2),(1,1,'c','c',3)`)
	exec(`INSERT INTO boosts(message_id,booster_id,content,created_at) SELECT id,1,'🔥',1 FROM messages`)
	exec("INSERT INTO message_files(message_id,filename,byte_size) SELECT id,'file',1 FROM messages")
	exec("INSERT INTO message_file_parts SELECT id,0,x'01' FROM messages")
	if err := chat.ReindexMessages(ctx, records); err != nil {
		t.Fatal(err)
	}
	exec("CREATE TRIGGER offline BEFORE INSERT ON grail_jobs_pending BEGIN SELECT RAISE(ABORT,'offline'); END")
	if err := chat.DestroyRoom(ctx, store, 1, 1, ""); err == nil {
		t.Fatal("accepted failed enqueue")
	}
	if room, err := chat.Rooms.Find(ctx, records, 1); err != nil || room.Type != chat.Open {
		t.Fatal(room, err)
	}
	rows("memberships", 1)
	rows("grail_cable_messages", 0)
	exec("DROP TRIGGER offline")

	invite, err := accounts.Invitations.Find(ctx, records, 1)
	if err != nil {
		t.Fatal(err)
	}
	var links accounts.MailLinks
	join := func(name string) error {
		_, opErr := links.Join(ctx, records, invite.Code, "", accounts.Registration{Name: name, Email: name + "@example.org", Password: "secret123456"})
		return opErr
	}
	if opErr := join("before"); opErr != nil {
		t.Fatal(opErr)
	}
	listener := &cable.Listener{Source: cable.Log{DB: records}}
	subs := map[int64]*cable.Subscription{}
	for _, id := range []int64{1, 2} {
		sub, subscribeErr := accounts.RemoteUser(id).Subscribe(ctx, listener)
		if subscribeErr != nil {
			t.Fatal(subscribeErr)
		}
		t.Cleanup(sub.Close)
		subs[id] = sub
	}
	db.SetMaxOpenConns(4)
	joined := make(chan error, 1)
	go func() { joined <- join("concurrent") }()
	err = chat.DestroyRoom(ctx, store, 1, 1, "")
	if joinErr := <-joined; err != nil || joinErr != nil {
		t.Fatal(err, joinErr)
	}
	if err := join("after"); err != nil {
		t.Fatal(err)
	}
	rows("memberships", 0)
	rows("messages", 3)
	rows("boosts", 3)
	rows("message_files", 3)
	rows("message_file_parts", 3)
	rows("message_search_index", 3)
	rows("rooms", 1)
	rows("grail_jobs_pending", 1)
	if err := chat.DestroyRoom(ctx, store, 1, 1, ""); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}

	// Revocation reaches idle sockets even when cleanup workers are stopped.
	deadline, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for id, sub := range subs {
		msg, err := sub.Next(deadline)
		if err != nil || string(msg.Payload) != `{"type":"disconnect","reconnect":true}` {
			t.Errorf("user %d: %q %v", id, msg.Payload, err)
		}
	}

	// Abort the second delete. A single transaction or a cascading room
	// delete would have rolled back the first message as well.
	exec("CREATE TRIGGER interrupt BEFORE DELETE ON messages WHEN OLD.id=2 BEGIN SELECT RAISE(ABORT,'interrupt'); END")
	poll, registerErr := chat.RoomCleanup(records)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	if ok, err := poll(ctx); !ok || err == nil {
		t.Fatalf("interruption: %v %v", ok, err)
	}
	rows("messages", 2)
	rows("boosts", 2)
	rows("message_files", 2)
	rows("message_file_parts", 2)
	rows("message_search_index", 2)
	rows("rooms", 1)
	exec("DROP TRIGGER interrupt")
	exec("UPDATE grail_jobs_pending SET available_at=0")
	exec("CREATE TRIGGER interrupt BEFORE DELETE ON grail_jobs_pending BEGIN SELECT RAISE(ABORT,'lost ack'); END")
	if ok, err := poll(ctx); !ok || err == nil || !strings.Contains(err.Error(), "lost ack") {
		t.Fatal(ok, err)
	}
	rows("rooms", 0)
	rows("grail_jobs_pending", 1)
	exec("DROP TRIGGER interrupt")
	exec("UPDATE grail_jobs_pending SET available_at=0")
	if ok, err := poll(ctx); !ok || err != nil {
		t.Fatal(ok, err)
	}
	rows("rooms", 0)
	rows("messages", 0)
	rows("boosts", 0)
	rows("message_files", 0)
	rows("message_file_parts", 0)
	rows("message_search_index", 0)
	rows("grail_jobs_pending", 0)
}
