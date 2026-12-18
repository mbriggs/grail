package main

import (
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
)

// A previously loaded graph is a snapshot. Each new query must enforce the
// current membership, room and search filters, including the cursor lookup.
func TestMessageReachability(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), database(t)
	installed(t, db)
	_, err := db.Exec(ctx, `INSERT INTO rooms(name,creator_id,kind) VALUES ('Other',1,'closed');
 INSERT INTO messages(room_id,creator_id,body,created_at) VALUES
 (1,1,'match',now()),(2,1,'match',now()),(1,1,'other',now()),
 (2,1,'other',now()),(1,1,'match',now()),(2,1,'match',now())`)
	check(t, err)
	u, err := chat.Users.Where(chat.Users.ID.Eq(1)).Preload(chat.Users.RoomsThroughMemberships).Sole(ctx, db)
	check(t, err)
	if len(u.RoomsThroughMemberships) != 1 || u.RoomsThroughMemberships[0].ID != 1 {
		t.Fatal("expected only the original room")
	}
	for _, step := range []struct {
		change string
		hits   []int64
	}{
		{"", []int64{1, 5}},
		{"INSERT INTO memberships(user_id,room_id) VALUES(1,2)", []int64{1, 2, 5, 6}},
		{"DELETE FROM memberships WHERE user_id=1 AND room_id=1", []int64{2, 6}},
		{"DELETE FROM memberships WHERE user_id=1 AND room_id=2", nil},
		{"INSERT INTO memberships(user_id,room_id) VALUES(1,1)", []int64{1, 5}},
	} {
		if step.change != "" {
			_, err := db.Exec(ctx, step.change)
			check(t, err)
		}
		assertRows := func(operation string, room, anchor int64, rows []chat.Message, err error, want []int64, wantErr error) {
			t.Helper()
			var got []int64
			for _, row := range rows {
				got = append(got, row.ID)
			}
			if !errors.Is(err, wantErr) || !slices.Equal(got, want) {
				t.Fatalf("after %q %s room %d anchor %d got %v (%v), want %v (%v)", step.change, operation, room, anchor, got, err, want, wantErr)
			}
		}
		matches, err := u.SearchMessages(ctx, db, "match")
		assertRows("search", 0, 0, matches, err, step.hits, nil)
		for _, room := range []int64{1, 2} {
			var all, filtered []int64
			if slices.Contains(step.hits, room) {
				all = []int64{room, room + 2, room + 4}
				filtered = []int64{room, room + 4}
			}
			for anchor := int64(1); anchor <= 6; anchor++ {
				window, err := u.MessagesAround(ctx, db, room, anchor)
				if slices.Contains(all, anchor) {
					assertRows("around", room, anchor, window, err, all, nil)
				} else {
					assertRows("around", room, anchor, window, err, nil, pgx.ErrNoRows)
				}
				before, bErr := u.MessagesPage(ctx, db, room, chat.Cursor{Before: anchor, Search: "match"})
				after, aErr := u.MessagesPage(ctx, db, room, chat.Cursor{After: anchor, Search: "match"})
				i := slices.Index(filtered, anchor)
				if i < 0 {
					assertRows("before", room, anchor, before, bErr, nil, pgx.ErrNoRows)
					assertRows("after", room, anchor, after, aErr, nil, pgx.ErrNoRows)
					continue
				}
				assertRows("before", room, anchor, before, bErr, filtered[:i], nil)
				assertRows("after", room, anchor, after, aErr, filtered[i+1:], nil)
			}
		}
	}
}
