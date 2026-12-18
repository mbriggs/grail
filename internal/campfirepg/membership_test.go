package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"slices"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record"
)

func TestLargeRoomMembership(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), database(t)
	installed(t, db)
	const size = 1 << 16
	_, err := db.Exec(ctx, `INSERT INTO users(name,email_address,password_digest)
 SELECT 'Member', i || '@example.org', 'unused' FROM generate_series(2,$1::int) i`, size)
	check(t, err)
	actor := chat.User{ID: 1}
	ids := make([]int64, size)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	edit := chat.SharedRoom{Name: "Group", Kind: "closed", Members: ids}
	room, err := edit.Save(ctx, db, actor, 0)
	check(t, err)
	members := chat.Memberships.Where(chat.Memberships.RoomID.Eq(room.ID))
	got, err := record.Pluck(ctx, db, chat.Memberships.UserID.SelectFrom(members.Order(chat.Memberships.UserID.Asc())))
	check(t, err)
	if !slices.Equal(got, ids) {
		t.Fatalf("expected the full set, got %d members", len(got))
	}
	// Member 2 must survive in the other room even though this edit removes them.
	_, err = db.Exec(ctx, "INSERT INTO memberships(room_id,user_id) VALUES(1,2)")
	check(t, err)
	// Keep only the first and last. The input still exceeds the bind limit.
	for i := 1; i < size-1; i++ {
		ids[i] = 1
	}
	ids[0], ids[size-1] = ids[size-1], ids[0]
	original := slices.Clone(ids)
	_, err = edit.Save(ctx, db, actor, room.ID)
	check(t, err)
	if !slices.Equal(ids, original) {
		t.Fatal("grant modified the submitted IDs")
	}
	got, err = record.Pluck(ctx, db, chat.Memberships.UserID.SelectFrom(members.Order(chat.Memberships.UserID.Asc())))
	check(t, err)
	if !slices.Equal(got, []int64{1, size}) {
		t.Fatal(len(got))
	}
	count, err := chat.Memberships.Where(chat.Memberships.RoomID.Eq(1), chat.Memberships.UserID.Eq(2)).Count(ctx, db)
	check(t, err)
	if count != 1 {
		t.Fatal("changed unrelated room", count)
	}
}

func TestRoomGrantRollback(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), database(t)
	installed(t, db)
	_, err := db.Exec(ctx, `INSERT INTO users(name,email_address,password_digest,status) VALUES
 ('Bea','b@example.org','x','active'),('Cal','c@example.org','x','deactivated');
 UPDATE memberships SET involvement='nothing' WHERE room_id=1`)
	check(t, err)
	actor := chat.User{ID: 1}
	for _, members := range [][]int64{nil, {1, 2, 999}, {1, 2, 3}} {
		_, err := (chat.SharedRoom{Name: "Renamed", Kind: "closed", Members: members}).Save(ctx, db, actor, 1)
		if len(members) == 0 {
			var issues model.Errors[chat.Room]
			if !errors.As(err, &issues) {
				t.Fatal("expected validation failure", err)
			}
		} else if !errors.Is(err, chat.ErrRoom) {
			t.Fatal(members, err)
		}
		room, err := chat.Rooms.Find(ctx, db, 1)
		check(t, err)
		only, err := chat.Memberships.Where(chat.Memberships.RoomID.Eq(1)).Sole(ctx, db)
		check(t, err)
		if room.Name != "All Talk" || room.Kind != "open" || only.UserID != 1 || only.Involvement != "nothing" {
			t.Fatal("partial grant", members, room, only)
		}
	}
}

func TestRailsMembershipSets(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	ctx, db := t.Context(), database(t)
	installed(t, db)
	_, err := db.Exec(ctx, `INSERT INTO users(name,email_address,password_digest) VALUES
 ('Bea','b@example.org','x'),('Cal','c@example.org','x')`)
	check(t, err)
	cmd := exec.CommandContext(ctx, "ruby", "-I"+root+"/activemodel/lib", "-I"+root+"/activerecord/lib", "-I"+root+"/activesupport/lib", "testdata/membership.rb")
	cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+db.Config().ConnString())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var want struct{ Included, Excluded, Kept, Replaced []int64 }
	check(t, json.Unmarshal(out, &want))
	large := make([]int64, 1<<16)
	for i := range large {
		large[i] = int64(i + 2)
	}
	p := arel.EqAny(chat.Users.ID, large)
	for _, tc := range []struct {
		p   arel.Predicate[*chat.User]
		ids []int64
	}{{p, want.Included}, {p.Not(), want.Excluded}} {
		got, err := record.Pluck(ctx, db, chat.Users.ID.SelectFrom(chat.Users.Where(tc.p).Order(chat.Users.ID.Asc())))
		check(t, err)
		if !slices.Equal(got, tc.ids) {
			t.Fatal(got, tc.ids)
		}
	}
	for _, tc := range []struct {
		members, want []int64
		rejected      bool
	}{
		{[]int64{1, 2, 99}, want.Kept, true}, {[]int64{3, 2, 1, 2}, want.Replaced, false},
	} {
		_, err := (chat.SharedRoom{Name: "Group", Kind: "closed", Members: tc.members}).Save(ctx, db, chat.User{ID: 1}, 1)
		if tc.rejected {
			if !errors.Is(err, chat.ErrRoom) {
				t.Fatal(err)
			}
		} else {
			check(t, err)
		}
		got, err := record.Pluck(ctx, db, chat.Memberships.UserID.SelectFrom(chat.Memberships.Where(chat.Memberships.RoomID.Eq(1)).Order(chat.Memberships.UserID.Asc())))
		check(t, err)
		if !slices.Equal(got, tc.want) {
			t.Fatal(got, tc.want)
		}
	}
}
