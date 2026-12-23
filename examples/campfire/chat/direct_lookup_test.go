package chat

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

func TestDirectLookup(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	create := func(kind string, users ...int64) Room {
		t.Helper()
		r, err := (RoomChange{Type: kind, Name: "Discussion", Users: users}).Save(ctx, events.Store{DB: records}, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	checkMembers := func(kind, want string) Room {
		t.Helper()
		room := create(kind, 1, 2)
		members, err := Memberships.Where(Memberships.RoomID.Eq(room.ID)).All(ctx, records)
		if err != nil || len(members) != 2 {
			t.Fatal(len(members), err)
		}
		for _, member := range members {
			if member.Involvement != want {
				t.Fatalf("%s membership: %s", kind, member.Involvement)
			}
		}
		return room
	}
	checkMembers(Closed, "mentions")
	room := checkMembers(Direct, "everything")
	if got, err := RoomFor(ctx, records, 2, room.ID); err != nil || got.ID != room.ID {
		t.Fatalf("member lookup for direct room: %d, %v", got.ID, err)
	}
	if _, err := SharedRoom(ctx, records, 2, room.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("shared room lookup for direct room: %v", err)
	}
	reader, take := testdb.SQLiteQueries(t, db)
	check := func() {
		t.Helper()
		pair := RoomChange{Type: Direct, Users: []int64{2, 1, 1}}
		got, err := pair.directFor(ctx, sqlite.Wrap(reader), 2)
		if reads := take(); err != nil || got.ID != room.ID || reads != 1 {
			t.Fatal(got.ID, reads, err)
		}
	}
	check()
	for i := range 5 {
		id := int64(i + 3)
		if _, err := db.ExecContext(t.Context(), "INSERT INTO users(id,name,password_digest) VALUES(?,'Other','x')", id); err != nil {
			t.Fatal(err)
		}
		create(Direct, 2, id)
	}
	check()
}

func TestDirectRoomOwner(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	db.SetMaxOpenConns(2)
	other, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, other)
	if _, execErr := other.ExecContext(ctx, "PRAGMA busy_timeout=0"); execErr != nil {
		t.Fatal(execErr)
	}

	pair := RoomChange{Type: Direct, Users: []int64{2}}
	records := sqlite.Wrap(db)
	existing, err := pair.Save(ctx, events.Store{DB: records}, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	rollback := errors.New("rollback owner")
	err = records.Transaction(ctx, func(tx record.Tx) error {
		found, saveErr := pair.Save(ctx, events.Store{DB: tx}, 1, 0)
		if saveErr != nil || found.ID != existing.ID {
			t.Fatal(found.ID, saveErr)
		}
		// Even a lookup that didn't write must retain the writer reservation.
		_, beginErr := other.ExecContext(ctx, "BEGIN IMMEDIATE")
		var busy interface{ Code() int }
		if !errors.As(beginErr, &busy) || busy.Code() != 5 {
			t.Fatalf("expected SQLITE_BUSY, got %v", beginErr)
		}
		bad := RoomChange{Type: Direct, Users: []int64{999}}
		if _, opErr := bad.Save(ctx, events.Store{DB: tx}, 1, 0); !errors.Is(opErr, ErrRoomInput) {
			t.Fatal(opErr)
		}
		check := Rooms.Where(Rooms.Type.Eq(Direct))
		if count, countErr := check.Count(ctx, tx); countErr != nil || count != 1 {
			t.Fatal(count, countErr)
		}
		if _, opErr := (RoomChange{Type: Direct}).Save(ctx, events.Store{DB: tx}, 1, 0); opErr != nil {
			return opErr
		}
		return rollback
	})
	if !errtree.Exact(err, rollback) {
		t.Fatal(err)
	}
	if _, err := other.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	if _, err := other.ExecContext(ctx, "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	checkHistory(t, db, map[string]int{"rooms WHERE type='Rooms::Direct'": 1, "memberships WHERE room_id<>1": 2})
}
