package pg_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

// Check the rows that survive a stale destruction, not just its error.
func TestRailsOwnedMessage(t *testing.T) {
	ctx := t.Context()
	const ddl = `CREATE TEMPORARY TABLE rooms(id integer PRIMARY KEY);
INSERT INTO rooms VALUES (1);
CREATE TEMPORARY TABLE messages(id integer PRIMARY KEY, room_id integer NOT NULL REFERENCES rooms(id), body text NOT NULL, lock_version integer NOT NULL DEFAULT 0);`
	db, want := railsComparison(t, `
class Room < ActiveRecord::Base
  has_many :messages
end
class Message < ActiveRecord::Base
  belongs_to :room
end
ActiveRecord::Base.connection.execute("`+ddl+`")
draft = Room.find(1).messages.create!(id: 7, body: "draft")
edited = Message.find(7)
edited.update!(body: "edited")
stale = false
begin
  draft.destroy!
rescue ActiveRecord::StaleObjectError
  stale = true
end
saved = Message.find(7)
puts [draft.room_id, draft.lock_version, stale, saved.body, saved.lock_version].join(",")
edited.destroy!
puts Message.count
`)
	if _, err := db.Exec(ctx, ddl); err != nil {
		t.Fatal(err)
	}
	room := arel.Column[*ownedMessage, int64]("room_id")
	body := arel.Column[*ownedMessage, string]("body")
	id := arel.Column[*ownedMessage, int64]("id")
	store := pgStore[ownedMessage]("", "messages", []string{"id"}, []string{"id", "room_id", "body"}, nil).WithLockVersion()
	messages := store.ForOwner(store.Table().Where(room.Eq(1)), func(m ownedMessage, _ bool) ([]any, record.Row[ownedMessage], error) {
		return []any{m.ID, m.LockVersion}, nil, nil
	})
	draft, err := messages.Sync(ctx, pgdb.Wrap(db), nil, false, id.Set(7), body.Set("draft"))
	if err != nil {
		t.Fatal(err)
	}
	edited, err := messages.Sync(ctx, pgdb.Wrap(db), &draft, false, body.Set("edited"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = messages.Sync(ctx, pgdb.Wrap(db), &draft, true)
	stale := errors.Is(err, record.ErrStale)
	if !stale {
		t.Fatalf("stale deletion: %v", err)
	}
	saved, err := store.Find(ctx, pgdb.Wrap(db), 7)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = messages.Sync(ctx, pgdb.Wrap(db), &edited, true); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = db.QueryRow(ctx, "SELECT count(*) FROM messages").Scan(&count); err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprintf("%d,%d,%t,%s,%d\n%d\n", draft.RoomID, draft.LockVersion, stale, saved.Body, saved.LockVersion, count)
	if got != string(want) {
		t.Fatalf("Rails %q, Grail %q", want, got)
	}
}
