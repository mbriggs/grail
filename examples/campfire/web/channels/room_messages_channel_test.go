package channels_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/db"
	"github.com/mbriggs/grail/examples/campfire/web/channels"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

// A reconnect replays the original identifier, even when the member
// lost access between connections.
func TestRoomReplayAfterRevocation(t *testing.T) {
	ctx := t.Context()
	db := testdb.SQLite(t, database.Migrations)
	token, err := accounts.SetUp(ctx, db, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	names, err := signed.New[int64]("room/messages", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	name, err := names.Sign(1, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	id, err := json.Marshal(map[string]string{"channel": "RoomMessagesChannel", "signed_stream_name": name})
	if err != nil {
		t.Fatal(err)
	}
	server := channels.NewServer(db, names, "chat_session", nil)
	subscribe := func() error {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, "GET", "/cable", nil)
		// #nosec G124 -- Only the name and value are sent in a request.
		req.AddCookie(&http.Cookie{Name: "chat_session", Value: token})
		conn, err := server.Connect(req)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Remote.Close()
		ch, err := conn.Channels["RoomMessagesChannel"](ctx, id)
		if err == nil {
			ch.Close()
		}
		return err
	}
	if err := subscribe(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "DELETE FROM memberships WHERE room_id=1 AND user_id=1"); err != nil {
		t.Fatal(err)
	}
	if err := subscribe(); !errors.Is(err, actioncable.ErrReject) {
		t.Fatalf("resubscribed after revocation: %v", err)
	}
}
