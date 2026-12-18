package web_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/examples/once/chat"
	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
)

// Stop the same cleanup on either side of its first page commit. The child
// exits inside the synchronous observer without running any deferred cleanup.
func TestModerationRecovery(t *testing.T) {
	ctx := t.Context()
	const stopped = 73
	if path := os.Getenv("GRAIL_ONCE_REMOVAL_CHILD"); path != "" {
		db, err := sqlite.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		stop := job.EventKind(os.Getenv("GRAIL_ONCE_STOP_AT"))
		ctx = job.WithObserver(ctx, func(_ context.Context, e job.Event) {
			if e.Queue == string(accounts.Removals) && e.Kind == stop && e.Err == nil {
				os.Exit(stopped)
			}
		})
		ok, err := chat.BannedContent(db, web.LoadMessageStreams().Remove)(ctx)
		t.Fatalf("missed %s: worked=%v err=%v", stop, ok, err)
	}

	db, _, _ := twoReaders(t)
	var path string
	if err := db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<51)
 INSERT INTO messages(id,room_id,creator_id,body,client_message_id,created_at)
 SELECT n,1+n%2,2,'spam',n,n FROM seq`); err != nil {
		t.Fatal(err)
	}
	if err := accounts.SetBan(ctx, db, 1, 2, true); err != nil {
		t.Fatal(err)
	}
	crash := func(at job.EventKind) {
		t.Helper()
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestModerationRecovery$")
		cmd.Env = append(os.Environ(), "GRAIL_ONCE_REMOVAL_CHILD="+path, "GRAIL_ONCE_STOP_AT="+string(at))
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != stopped {
			t.Fatalf("stopping at %s: %v %s", at, err, out)
		}
	}
	check := func(removed, jobs, leased int) {
		t.Helper()
		var rows, pending, claimed int
		if err := db.QueryRow(`SELECT (SELECT count(*) FROM messages),count(*),count(token)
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
	if _, err := db.Exec("UPDATE grail_jobs_pending SET available_at=0 WHERE queue=?", accounts.Removals); err != nil {
		t.Fatal(err)
	}
	crash(job.Completed)
	check(50, 1, 0)
	if ok, err := chat.BannedContent(db, web.LoadMessageStreams().Remove)(ctx); !ok || err != nil {
		t.Fatal(ok, err)
	}
	check(51, 0, 0)
}

// DELETE RETURNING does not guarantee order. Compare the complete multiset
// per room so a duplicate cannot mask a missing or misdirected removal.
func checkRemovalEvents(t *testing.T, db *sql.DB, removed int) {
	t.Helper()
	for room := int64(1); room <= 2; room++ {
		events, err := (cable.SQLite{DB: db}).Read(t.Context(), chat.Topic(room), 0, 100)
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
