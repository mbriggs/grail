package web_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

// Stop the same cleanup on either side of its first page commit. The child
// blocks inside the synchronous observer until the parent kills it.
func TestModerationRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	if path := os.Getenv("GRAIL_CAMPFIRE_REMOVAL_CHILD"); path != "" {
		db, err := sqlite.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, db)
		stop := job.EventKind(os.Getenv("GRAIL_CAMPFIRE_STOP_AT"))
		ctx = job.WithObserver(ctx, func(eventCtx context.Context, e job.Event) {
			if e.Queue == string(accounts.Removals) && e.Kind == stop && e.Err == nil {
				if stopErr := testcases.AwaitKill(eventCtx); stopErr != nil {
					t.Error(stopErr)
				}
			}
		})
		poll, registerErr := chat.BannedContent(db, web.LoadMessageStreams().Remove)
		if registerErr != nil {
			t.Fatal(registerErr)
		}
		ok, err := poll(ctx)
		t.Fatalf("missed %s: worked=%v err=%v", stop, ok, err)
	}

	db, _, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	path := testdb.SQLitePath(t, db)
	if _, err := db.ExecContext(t.Context(), `WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<51)
 INSERT INTO messages(id,room_id,creator_id,body,client_message_id,created_at)
 SELECT n,1+n%2,2,'spam',n,n FROM seq`); err != nil {
		t.Fatal(err)
	}
	if err := accounts.SetBan(ctx, events.Store{DB: records}, 1, 2, true); err != nil {
		t.Fatal(err)
	}
	crash := func(at job.EventKind) {
		t.Helper()
		if err := testcases.KillChild(ctx, t.Name(), "GRAIL_CAMPFIRE_REMOVAL_CHILD="+path, "GRAIL_CAMPFIRE_STOP_AT="+string(at)); err != nil {
			t.Fatalf("stopping at %s: %v", at, err)
		}
	}
	check := func(removed, jobs, leased int) {
		t.Helper()
		var rows, pending, claimed int
		if err := db.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM messages),count(*),count(token)
 FROM grail_jobs_pending WHERE queue=?`, accounts.Removals).Scan(&rows, &pending, &claimed); err != nil {
			t.Fatal(err)
		}
		if rows != 51-removed || pending != jobs || claimed != leased {
			t.Fatalf("after %d removals: messages=%d jobs=%d leased=%d", removed, rows, pending, claimed)
		}
		checkRemovalEvents(t, db, removed)
	}

	crash(job.Enqueue)
	check(0, 1, 1)
	// Expire the abandoned claim without clearing its token or sleeping.
	if _, err := db.ExecContext(t.Context(), "UPDATE grail_jobs_pending SET available_at=0 WHERE queue=?", accounts.Removals); err != nil {
		t.Fatal(err)
	}
	crash(job.Completed)
	check(50, 1, 0)
	poll, registerErr := chat.BannedContent(records, web.LoadMessageStreams().Remove)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	if ok, err := poll(ctx); !ok || err != nil {
		t.Fatal(ok, err)
	}
	check(51, 0, 0)
}

// DELETE RETURNING does not guarantee order. Compare the complete multiset
// per room so a duplicate cannot mask a missing or misdirected removal.
func checkRemovalEvents(t *testing.T, db *sql.DB, removed int) {
	t.Helper()
	for room := int64(1); room <= 2; room++ {
		events, err := (cable.Log{DB: sqlite.Wrap(db)}).Read(t.Context(), chat.Topic(room), 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		var want, got []string
		for id := 1; id <= removed; id++ {
			if int64(1+id%2) == room {
				want = append(want, fmt.Sprintf(`<turbo-stream action="remove" target="message_%d"></turbo-stream>`, id))
			}
		}
		for _, event := range events {
			got = append(got, strings.TrimSpace(string(event.Payload)))
		}
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("room %d removals: got %q, want %q", room, got, want)
		}
	}
}
