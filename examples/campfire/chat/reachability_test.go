package chat

import (
	"context"
	"database/sql"
	"errors"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

// Once searches across rooms separately from paging a room. A post that
// does not match the search is still a valid cursor in its own room.
func TestMessageReachability(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO rooms(name,creator_id,type) VALUES('Other',1,'Rooms::Closed');
 INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES
 (1,1,'match','a',1),(2,1,'match','b',1),(1,1,'other','c',1),
 (2,1,'other','d',1),(1,1,'match','e',1),(2,1,'match','f',1)`)
	if err := ReindexMessages(ctx, records); err != nil {
		t.Fatal(err)
	}
	check := func(h History, got []Post, err error, want []int64, wantErr error) {
		t.Helper()
		var ids []int64
		for _, p := range got {
			ids = append(ids, p.ID)
		}
		if !errors.Is(err, wantErr) || !slices.Equal(ids, want) {
			t.Fatalf("%+v: got %v (%v), want %v (%v)", h, ids, err, want, wantErr)
		}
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
			exec(step.change)
		}
		matches, err := SearchMessages(ctx, records, 1, "match", "")
		check(History{}, matches, err, step.hits, nil)
		for _, room := range []int64{1, 2} {
			var all []int64
			denied := sql.ErrNoRows
			if slices.Contains(step.hits, room) {
				all = []int64{room, room + 2, room + 4}
				denied = nil
			}
			for anchor := int64(1); anchor <= 6; anchor++ {
				h := History{Viewer: 1, Room: room, Around: []int64{anchor}}
				posts, err := h.Page(ctx, records)
				// Foreign permalinks fall back to the latest page of the requested room.
				check(h, posts, err, all, denied)
				timeline, err := h.Timeline(ctx, records)
				check(h, timeline.Posts, err, all, denied)
				checkRoomCursors(t, db, room, anchor, all)
			}
		}
	}
	ref := MessageRef{Room: 1, Viewer: accounts.Viewer{UserID: 1}, ID: 1}
	render := func(Post) ([]byte, error) { return []byte("ok"), nil }
	if _, err := ref.Update(ctx, store, Draft{Body: "changed"}, render); err != nil {
		t.Fatal(err)
	}
	matches, err := SearchMessages(ctx, records, 1, "match", "")
	check(History{}, matches, err, []int64{5}, nil)
	checkRoomCursors(t, db, 1, 1, []int64{1, 3, 5})
	if _, destroyErr := ref.Destroy(ctx, store, renderRemoval); destroyErr != nil {
		t.Fatal(destroyErr)
	}
	checkRoomCursors(t, db, 1, 1, []int64{3, 5})
	h := History{Viewer: 1, Room: 1, Around: []int64{1}}
	posts, err := h.Page(ctx, records)
	check(h, posts, err, []int64{3, 5}, nil)
}

func checkRoomCursors(t *testing.T, db *sql.DB, room, anchor int64, all []int64) {
	records := sqlite.Wrap(db)
	t.Helper()
	ctx := t.Context()
	for _, h := range []History{{Viewer: 1, Room: room, Before: anchor}, {Viewer: 1, Room: room, After: anchor}} {
		var want []int64
		var wantErr error
		if i := slices.Index(all, anchor); i < 0 {
			wantErr = sql.ErrNoRows
		} else if h.Before != 0 {
			want = all[:i]
		} else {
			want = all[i+1:]
		}
		posts, err := h.Page(ctx, records)
		var got []int64
		for _, p := range posts {
			got = append(got, p.ID)
		}
		bot, botErr := countAndRead(ctx, records, h)
		var api []int64
		for _, p := range bot.Posts {
			api = append(api, p.ID)
		}
		if !slices.Equal(got, want) || !slices.Equal(api, want) || !errors.Is(err, wantErr) || !errors.Is(botErr, wantErr) {
			t.Fatalf("%+v: web %v (%v), bot %v (%v), want %v (%v)", h, got, err, api, botErr, want, wantErr)
		}
	}
}

func TestHistoryCursorReads(t *testing.T) {
	t.Parallel()
	db, _ := presenceDB(t)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at)
 VALUES(1,1,'one','a',1),(1,1,'two','b',1),(1,1,'three','c',1)`); err != nil {
		t.Fatal(err)
	}
	for _, h := range []History{{Viewer: 1, Room: 1, Before: 2}, {Viewer: 1, Room: 1, After: 2}} {
		ranges := 0
		probe := &readProbe{DB: sqlite.Wrap(db), observe: func(query string, args ...any) {
			if strings.Contains(query, "FROM messages m") || strings.Contains(query, "FROM message_cards m") {
				plan := testdb.SQLitePlan(t, db, query, args...)
				if !strings.Contains(plan, "messages_room (room_id=? AND created_at") || strings.Contains(plan, "TEMP B-TREE") {
					t.Fatalf("expected an indexed cursor range for %+v:\n%s", h, plan)
				}
				ranges++
			}
		}}
		posts, err := h.page(t.Context(), probe)
		if err != nil || len(posts) != 1 || probe.reads != 2 {
			t.Errorf("%+v browser: %d posts, %d reads, %v", h, len(posts), probe.reads, err)
		}
		probe.reads = 0
		page, err := countAndRead(t.Context(), probe, h)
		if err != nil || len(page.Posts) != 1 || probe.reads != 2 {
			t.Errorf("%+v bot: %d posts, %d reads, %v", h, len(page.Posts), probe.reads, err)
		}
		if ranges != 2 {
			t.Fatalf("checked %d cursor plans, want browser and bot", ranges)
		}
	}
}

func TestMessageWriteDuringRemoval(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"post", "edit"} {
		for _, outcome := range []string{"commit", "rollback"} {
			t.Run(op+"/"+outcome, func(t *testing.T) {
				db, _ := presenceDB(t)
				if _, err := db.ExecContext(t.Context(), `INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,2,'before','a',1);
 INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 VALUES(1,'device','key','auth','agent',1,1)`); err != nil {
					t.Fatal(err)
				}
				writer, calls := testdb.SQLiteQueries(t, db)
				writerRecords := sqlite.Wrap(writer)
				writerStore := events.Store{DB: writerRecords}
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer testcases.Rollback(t, tx)
				if _, execErr := tx.ExecContext(t.Context(), "DELETE FROM memberships WHERE room_id=1 AND user_id=2"); execErr != nil {
					t.Fatal(execErr)
				}

				// WAL readers still see permission while the removal is pending.
				ref := MessageRef{Room: 1, ID: 1, Viewer: accounts.Viewer{UserID: 2}}
				if allowed, canEditErr := ref.CanEdit(ctx, writerRecords); canEditErr != nil || !allowed {
					t.Fatal(allowed, canEditErr)
				}
				calls()
				done := make(chan error, 1)
				go func() {
					draft := Draft{Body: "changed"}
					render := func(Post) ([]byte, error) { return []byte("changed"), nil }
					var writeErr error
					if op == "post" {
						_, writeErr = draft.Publish(ctx, writerStore, 1, 2, render)
					} else {
						_, writeErr = ref.Update(ctx, writerStore, draft, render)
					}
					done <- writeErr
				}()
				// The counter advances on entry to the driver, before BEGIN IMMEDIATE returns.
				for calls() == 0 {
					if ctx.Err() != nil {
						t.Fatal(ctx.Err())
					}
					runtime.Gosched()
				}
				if outcome == "commit" {
					err = tx.Commit()
				} else {
					err = tx.Rollback()
				}
				if err != nil {
					t.Fatal(err)
				}
				err = <-done
				if outcome == "commit" {
					if !errors.Is(err, sql.ErrNoRows) {
						t.Fatalf("removed writer: %v", err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
				type state struct {
					original                   string
					rows, unread, jobs, events int
				}
				var got state
				err = db.QueryRowContext(t.Context(), `SELECT body, (SELECT count(*) FROM messages),
 (SELECT count(unread_at) FROM memberships),
 (SELECT count(*) FROM grail_jobs_pending),
 (SELECT count(*) FROM grail_cable_messages)
 FROM messages WHERE id=1`).Scan(&got.original, &got.rows, &got.unread, &got.jobs, &got.events)
				if err != nil {
					t.Fatal(err)
				}
				want := state{"before", 1, 0, 0, 0}
				if outcome == "rollback" {
					if op == "post" {
						want = state{"before", 2, 1, 1, 2}
					} else {
						want = state{"changed", 1, 0, 0, 1}
					}
				}
				if got != want {
					t.Fatalf("got %+v, want %+v", got, want)
				}
			})
		}
	}
}
