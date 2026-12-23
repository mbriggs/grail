package chat

import (
	"errors"
	"slices"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

func TestMemberAccountStatus(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	pool, _ := presenceDB(t)
	poolRecords := sqlite.Wrap(pool)
	db, queries := testdb.SQLiteQueries(t, pool)
	check := func(user int64, want bool) {
		t.Helper()
		got, err := Member(ctx, sqlite.Wrap(db), user, 1)
		if n := queries(); err != nil || got != want || n != 1 {
			t.Fatalf("user %d membership %v, want %v in one query, got %d queries, %v", user, got, want, n, err)
		}
	}
	check(2, true)
	for _, ban := range []bool{true, false} {
		if err := accounts.SetBan(ctx, events.Store{DB: poolRecords}, 1, 2, ban); err != nil {
			t.Fatal(err)
		}
		if _, err := Memberships.Find(ctx, poolRecords, 1, 2); err != nil {
			t.Fatalf("ban should preserve membership: %v", err)
		}
		check(2, !ban)
		check(1, true)
	}
}

func TestRoomMembershipRevision(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO users(name,email_address,password_digest) VALUES('Cal','c@example.org','x');
 UPDATE memberships SET involvement='nothing', unread_at=42 WHERE room_id=1 AND user_id=1`); err != nil {
		t.Fatal(err)
	}
	before, err := Memberships.Find(ctx, records, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	change := RoomChange{Name: "Private", Type: Closed, Users: []int64{1, 3, 3}}
	if _, saveErr := change.Save(ctx, events.Store{DB: records}, 1, 1); saveErr != nil {
		t.Fatal(saveErr)
	}
	members, err := Memberships.Where(Memberships.RoomID.Eq(1)).Order(Memberships.UserID.Asc()).All(ctx, records)
	if err != nil || len(members) != 2 {
		t.Fatalf("members: %v, %v", members, err)
	}
	if kept := members[0]; kept.UserID != 1 || kept.AccessID != before.AccessID || kept.Involvement != "nothing" || kept.UnreadAt == nil || *kept.UnreadAt != 42 {
		t.Fatalf("retained membership changed: %+v", kept)
	}
	if added := members[1]; added.UserID != 3 || added.Involvement != "mentions" || added.UnreadAt != nil {
		t.Fatalf("new membership: %+v", added)
	}
}

func TestRoomGrantRollback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	if err := accounts.SetBan(ctx, events.Store{DB: records}, 1, 2, true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO users(name,email_address,password_digest) VALUES('Cal','c@example.org','x');
 UPDATE memberships SET involvement='nothing' WHERE room_id=1`); err != nil {
		t.Fatal(err)
	}
	original, err := Rooms.Find(ctx, records, 1)
	if err != nil {
		t.Fatal(err)
	}
	writer, queries := testdb.SQLiteQueries(t, db)
	for _, ids := range [][]int64{nil, {1, 3, 999}, {1, 3, 2}} {
		_, err := (RoomChange{Name: "Renamed", Type: Closed, Users: ids}).Save(ctx, events.Store{DB: sqlite.Wrap(writer)}, 1, 1)
		if n := queries(); len(ids) == 0 && n != 0 {
			t.Errorf("empty membership list used %d statements before rejection", n)
		}
		if !errors.Is(err, ErrRoomInput) {
			t.Errorf("grantees %v: %v", ids, err)
		}
		room, err := Rooms.Find(ctx, records, 1)
		if err != nil || room.Name != original.Name || room.Type != original.Type {
			t.Fatalf("room changed for %v: %v %v", ids, room, err)
		}
		members, err := Memberships.Where(Memberships.RoomID.Eq(1)).Order(Memberships.UserID.Asc()).All(ctx, records)
		if err != nil || len(members) != 2 || members[0].UserID != 1 || members[1].UserID != 2 || members[0].Involvement != "nothing" || members[1].Involvement != "nothing" {
			t.Fatalf("partial grant for %v: %v %v", ids, members, err)
		}
	}
}

func TestLargeRoomMembership(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	const size = 1 << 16
	if _, err := db.ExecContext(t.Context(), `WITH RECURSIVE people(id) AS (VALUES(3) UNION ALL SELECT id+1 FROM people WHERE id<?)
 INSERT INTO users(id,name,email_address,password_digest) SELECT id,'Member',id||'@example.org','x' FROM people`, size); err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, size)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	edit := RoomChange{Name: "Group", Type: Closed, Users: ids}
	room, err := edit.Save(ctx, store, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want []int64) {
		t.Helper()
		q := Memberships.Where(Memberships.RoomID.Eq(room.ID)).Order(Memberships.UserID.Asc())
		got, err := record.Pluck(ctx, records, Memberships.UserID.SelectFrom(q))
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("got %d members, want %d: %v", len(got), len(want), err)
		}
	}
	check(ids)
	for i := range ids {
		ids[i] = 1
	}
	ids[0] = size
	original := slices.Clone(ids)
	if _, err := edit.Save(ctx, store, 1, room.ID); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids, original) {
		t.Fatal("changed submitted IDs")
	}
	check([]int64{1, size})
	if _, err := Memberships.Find(ctx, records, 1, 2); err != nil {
		t.Fatal("unrelated membership", err)
	}
}
